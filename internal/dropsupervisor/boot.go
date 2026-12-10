//go:build linux && sites_drop

package dropsupervisor

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/pocketcontext-labs/pocketcontext-sites/internal/dropfiles"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/workspacecopy"
)

var errOwnerRestore = errors.New("owner selected a workspace copy")

type pending struct {
	App   string `json:"app"`
	Nonce string `json:"nonce"`
	Mode  string `json:"mode"`
}

func storePending(path string, p pending) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(p)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncFile(filepath.Dir(path))
}

func localDatabase(path string) (bool, error) {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		for _, end := range []string{"-wal", "-journal", "-shm"} {
			if _, sideErr := os.Lstat(path + end); !errors.Is(sideErr, os.ErrNotExist) {
				return false, errors.New("incomplete local SQLite files require review")
			}
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !st.Mode().IsRegular() {
		return false, errors.New("local database must be a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	buf := make([]byte, 16)
	if _, err := io.ReadFull(f, buf); err != nil || !bytes.Equal(buf, []byte("SQLite format 3\x00")) {
		return false, errors.New("invalid local SQLite header")
	}
	return true, nil
}

func (s *service) cloud(ctx context.Context) error {
	if err := s.gate(ctx, "aws"); err != nil {
		return err
	}
	if s.fileReplica != "" {
		return nil
	}
	// With host services the node holds the credentials; the guest has only
	// the loopback endpoint and placeholder keys.
	if endpoint, err := dropfiles.HostEndpoint(); err != nil || endpoint != "" {
		return err
	}
	if os.Getenv("AWS_ROLE_ARN") == "" || os.Getenv("AWS_WEB_IDENTITY_TOKEN_FILE") == "" {
		return errors.New("guest workload identity settings unavailable")
	}
	for _, name := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI"} {
		if os.Getenv(name) != "" {
			return fmt.Errorf("unsupported credential source %s", name)
		}
	}
	// In async mode the runner publishes the token after the tenant starts.
	// Keep the same cold attempt open while that first token file is pending.
	for {
		st, err := os.Stat(os.Getenv("AWS_WEB_IDENTITY_TOKEN_FILE"))
		if err == nil && st.Size() > 0 {
			break
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := wait(ctx, 50*time.Millisecond); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) bootMode(ctx context.Context, record string) (string, error) {
	r := s.replica
	if err := workspacecopy.Apply(filepath.Dir(record), r.project, r.live, func(path string) error { return verifyIdentity(path, s.app) }, func(id string) error { return storePending(record, pending{App: s.app, Mode: "recovered", Nonce: id}) }); err != nil {
		return "", err
	}
	b, err := os.ReadFile(record)
	var p pending
	switch {
	case err == nil:
		if json.Unmarshal(b, &p) != nil || p.App != s.app || len(p.Nonce) != 32 {
			return "", errors.New("invalid pending startup record")
		}
		switch p.Mode {
		case "new", "recovered":
			if !s.localOnly && p.Mode == "new" {
				if err := s.enrollTrial(ctx, record, false); err != nil {
					return "", err
				}
			}
			return p.Mode, nil
		case "checking":
		default:
			return "", errors.New("unknown pending startup mode")
		}
	case errors.Is(err, os.ErrNotExist):
		exists, err := localDatabase(r.live)
		if err != nil {
			return "", err
		}
		if exists {
			if !s.localOnly {
				if err := s.enrollTrial(ctx, record, true); err != nil {
					return "", err
				}
			}
			return "local", nil
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return "", err
		}
		p = pending{App: s.app, Nonce: hex.EncodeToString(id[:]), Mode: "checking"}
		if err := storePending(record, p); err != nil {
			return "", err
		}
	default:
		return "", err
	}
	s.data("recovering", nil)
	s.mu.Lock()
	s.recoveries++
	s.markLocked("recovery_started")
	s.mu.Unlock()
	if err := s.gate(ctx, "recovery"); err != nil {
		return "", err
	}
	if s.localOnly && !s.bootstrap {
		return "", errors.New("local-only bootstrap requires a new Drop placement")
	}
	fresh := s.localOnly
	if !s.localOnly {
		if err := s.cloud(ctx); err != nil {
			return "", err
		}
	}
	if s.bootstrap && !s.localOnly {
		fresh, err = s.reserveNew(ctx, p.Nonce)
		if err != nil {
			return "", err
		}
	}
	if fresh {
		// A prior project snapshot with no live DB might still contain data:
		// require recovery or explicit operator reconciliation, never reinitialize it.
		if _, err := os.Lstat(r.project); !errors.Is(err, os.ErrNotExist) {
			return "", errors.New("cannot bootstrap over a preexisting project snapshot")
		}
		if s.localOnly {
			path := filepath.Join(filepath.Dir(record), "trial-enrollment.json")
			if previous, err := os.ReadFile(path); err == nil {
				var prior pending
				if json.Unmarshal(previous, &prior) != nil || prior != p {
					return "", errors.New("local trial volume lost its database")
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return "", err
			}
			if err := storePending(path, p); err != nil {
				return "", err
			}
		}
		p.Mode = "new"
	} else {
		if err := r.prepare(); err != nil {
			return "", err
		}
		s.mu.Lock()
		s.restores++
		s.markLocked("restore_started")
		s.mu.Unlock()
		if err := r.restore(ctx); err != nil {
			return "", err
		}
		s.mark("restore_finished")
		p.Mode = "recovered"
	}
	if err := storePending(record, p); err != nil {
		return "", err
	}
	return p.Mode, nil
}

func (s *service) enrollTrial(ctx context.Context, record string, verifyLocal bool) error {
	path := filepath.Join(filepath.Dir(record), "trial-enrollment.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var p pending
	if json.Unmarshal(raw, &p) != nil || p.App != s.app || len(p.Nonce) != 32 {
		return errors.New("invalid local trial enrollment")
	}
	if verifyLocal {
		if err := verifyIdentity(s.replica.live, s.app); err != nil {
			return err
		}
	}
	if err := s.cloud(ctx); err != nil {
		return err
	}
	ok, err := s.reserveNew(ctx, p.Nonce)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("replica namespace belongs to another enrollment")
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncFile(filepath.Dir(path))
}

func exited(err error) error {
	if err == nil {
		return errors.New("child process exited")
	}
	return err
}

// Probe an actual JS-registered Forms route. Core's /up can respond before we
// know whether the executable's authenticated application handlers are usable.
func (s *service) probeSites(ctx context.Context, client *http.Client) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+s.backend+"/api/context/query", strings.NewReader(`{"sql":"SELECT 1"}`))
	if err != nil {
		return false, err
	}
	req.Host = s.domain
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return false, ctx.Err()
	} // no listener yet, or the operation was cancelled
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		return false, fmt.Errorf("Sites read route returned HTTP %d to an anonymous readiness probe, expected 401", resp.StatusCode)
	}
	return true, nil
}

func (s *service) runBackend(ctx context.Context, mode, record string) error {
	path, err := os.Executable()
	if err != nil {
		return err
	}
	childCtx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := exec.CommandContext(childCtx, path, "drop-backend", mode)
	configureChild(cmd)
	var flushBuf [16]byte
	_, _ = rand.Read(flushBuf[:])
	flushSecret := hex.EncodeToString(flushBuf[:])
	s.mu.Lock()
	s.flushSecret = flushSecret
	s.mu.Unlock()
	cmd.Env = append(withMemoryLimit(os.Environ(), memoryBudgetForVM(readMemTotalBytes()).Backend), "POCKETCONTEXT_SITES_FLUSH_SECRET="+flushSecret)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	s.mu.Lock()
	s.mode = mode
	s.markLocked("backend_starting")
	s.mu.Unlock()
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	joined := false
	defer func() {
		stop()
		if !joined {
			<-done
		}
	}()
	httpClient := http.Client{Timeout: 350 * time.Millisecond, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	// A newly funded volume or a recovered host may have many originals to
	// transfer before serving. Each source has its own transfer timeout.
	probeCtx := ctx
	cancel := func() {}
	_, markerErr := os.Stat(filepath.Join(s.root, "sites", "private", "originals-enrolled"))
	if s.localOnly || (mode != "recovered" && !errors.Is(markerErr, os.ErrNotExist)) {
		probeCtx, cancel = context.WithTimeout(ctx, 90*time.Second)
	}
	defer cancel()
	for {
		select {
		case err := <-done:
			joined = true
			return exited(err)
		case <-probeCtx.Done():
			return probeCtx.Err()
		default:
		}
		ready, err := s.probeSites(probeCtx, &httpClient)
		if err != nil {
			return err
		}
		if ready {
			break
		}
		if err := wait(probeCtx, 15*time.Millisecond); err != nil {
			return err
		}
	}
	if mode != "local" {
		if err := verifyIdentity(s.replica.live, s.app); err != nil {
			return err
		}
		// The app, binding and SQLite WAL are durable before the pending
		// enrollment/restore record is removed or any request is admitted.
		if err := s.disk.wait(ctx); err != nil {
			return fmt.Errorf("persist initialized database: %w", err)
		}
		if err := os.Remove(record); err != nil {
			return err
		}
		if err := syncFile(filepath.Dir(record)); err != nil {
			return err
		}
	}
	s.mu.Lock()
	s.writer = cmd.Process
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.writer = nil; s.mu.Unlock() }()
	s.mark("data_ready")
	s.data("ready", nil)
	replCtx, stopReplication := context.WithCancel(ctx)
	replicationDone := make(chan struct{})
	go func() { s.replicate(replCtx); close(replicationDone) }()
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	running := true
	for running {
		select {
		case err = <-done:
			joined = true
			running = false
		case <-ctx.Done():
			err = ctx.Err()
			running = false
		case <-ticker.C:
			if _, statErr := os.Stat(filepath.Join(filepath.Dir(record), "owner-restore", "id")); statErr == nil {
				err = errOwnerRestore
				running = false
			}
		}
	}
	// Block new proxy requests before restarting the backend.
	s.data("starting", nil)
	stopReplication()
	<-replicationDone
	return exited(err)
}

func (s *service) replicate(ctx context.Context) {
	if s.localOnly {
		s.replication("disabled", nil)
		return
	}
	r := s.replica
	for ctx.Err() == nil {
		s.replication("starting", nil)
		err := s.cloud(ctx)
		if err == nil {
			err = r.prepare()
		}
		if err == nil {
			err = s.runLitestream(ctx)
		}
		s.replication("retrying", err)
		if ctx.Err() == nil {
			log.Printf("SitesDrop replication unavailable: %v", err)
		}
		if wait(ctx, time.Second) != nil {
			return
		}
	}
}

func (s *service) runLitestream(ctx context.Context) error {
	r := s.replica
	if err := os.Remove(r.socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	repCtx, stop := context.WithCancel(ctx)
	defer stop()
	cmd := r.command(repCtx, "replicate", "-config", r.cfg)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	s.mark("litestream_started")
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	joined := false
	defer func() {
		stop()
		if !joined {
			<-done
		}
	}()
	startCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	for {
		select {
		case err := <-done:
			joined = true
			return exited(err)
		default:
		}
		if st, err := os.Stat(r.socket); err == nil && st.Mode()&os.ModeSocket != 0 {
			break
		}
		if err := wait(startCtx, 30*time.Millisecond); err != nil {
			return err
		}
	}
	if _, err := r.sync(startCtx); err != nil {
		return err
	}
	s.replication("ready", nil)
	select {
	case err := <-done:
		joined = true
		return exited(err)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *service) runWorkers(ctx context.Context) error {
	dir := filepath.Join(s.root, "sites")
	for _, sub := range []string{"private", "project", "tools"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0700); err != nil {
			return err
		}
	}
	lock, err := lockVolume(filepath.Join(dir, "drop.lock"))
	if err != nil {
		return err
	}
	defer lock.Close()
	tmp, err := os.MkdirTemp("", "sites-drop-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	prefix := s.app + "/sites-drop/sqlite"
	destination := "s3://" + s.bucket + "/" + prefix
	if s.fileReplica != "" {
		u := url.URL{Scheme: "file", Path: filepath.Join(s.fileReplica, prefix)}
		destination = u.String()
	}
	s.replica = &replica{cfg: filepath.Join(tmp, "ls.yml"), socket: filepath.Join(tmp, "sync.sock"), live: filepath.Join(dir, "private", "live", "data.db"), project: filepath.Join(dir, "project", "sites.db"), binDir: filepath.Join(dir, "tools"), app: s.app, url: destination, region: s.region, syncInterval: s.syncInterval, endpoint: os.Getenv(dropfiles.EnvHostEndpoint)}
	// Open the filesystem holding the authoritative database, not TMPDIR or
	// the snapshot directory, which may be different mounts.
	liveDir := filepath.Dir(s.replica.live)
	if err := os.MkdirAll(liveDir, 0700); err != nil {
		return err
	}
	volume, err := os.Open(liveDir)
	if err != nil {
		return err
	}
	defer volume.Close()
	s.disk = &volumeBarrier{flush: func() error { return syncVolume(volume) }}
	record := filepath.Join(dir, "pending-start.json")
	for ctx.Err() == nil {
		s.mu.Lock()
		for s.draining && ctx.Err() == nil {
			next := s.changed
			s.mu.Unlock()
			select {
			case <-next:
			case <-ctx.Done():
			}
			s.mu.Lock()
		}
		s.mu.Unlock()
		if ctx.Err() != nil {
			return nil
		}
		s.data("starting", nil)
		attempt, cancel := context.WithTimeout(ctx, 2*time.Minute)
		mode, err := s.bootMode(attempt, record)
		cancel()
		if err == nil {
			err = s.runBackend(ctx, mode, record)
		}
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, errOwnerRestore) {
			continue
		}
		s.data("failed", err)
		log.Printf("SitesDrop backend unavailable: %v", err)
		if wait(ctx, time.Second) != nil {
			return nil
		}
	}
	return nil
}
