package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
	"github.com/pocketcontext-labs/pocketcontext-core/atomicfile"
	"github.com/pocketcontext-labs/pocketcontext-core/portablebackup"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/appconfig"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/sitesruntime"
)

func runPortableBackup(p *appserver.Project, a *args, pretty bool) error {
	if err := a.need(0, "backup --out FILE"); err != nil {
		return err
	}
	outPath := a.flags["out"]
	if outPath == "" {
		return fail(2, "usage: pocketcontext-sites backup --out FILE")
	}
	if _, err := os.Lstat(outPath); err == nil {
		return fail(2, "output file already exists: %s", outPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(1, "%v", err)
	}
	liveDB := appserver.NewStore(p).LivePath()
	if _, err := os.Stat(liveDB); errors.Is(err, os.ErrNotExist) {
		liveDB = p.DB
	}
	if _, err := os.Stat(liveDB); err != nil {
		return fail(1, "no database found at %s", liveDB)
	}
	if err := os.MkdirAll(p.Cache, 0700); err != nil {
		return fail(1, "%v", err)
	}
	if err := sitesruntime.CreatePortableBackup(context.Background(), p, outPath); err != nil {
		return fail(1, "%v", err)
	}
	f, err := os.Open(outPath)
	if err != nil {
		return fail(1, "%v", err)
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return fail(1, "%v", err)
	}
	Print(map[string]any{
		"backup": outPath,
		"bytes":  n,
		"sha256": hex.EncodeToString(h.Sum(nil)),
	}, pretty)
	return nil
}

func runPortableRestore(p *appserver.Project, a *args, pretty bool) error {
	if err := a.need(1, "restore FILE [--owner-email EMAIL] [--unpublish-all]"); err != nil {
		return err
	}
	zipPath := a.pos[0]
	if running, _ := appserver.Running(p); running {
		return fail(1, "stop the running server before restoring (`pocketcontext-sites stop`)")
	}
	projectDir := filepath.Dir(p.DB)
	if err := os.MkdirAll(projectDir, 0700); err != nil {
		return fail(1, "%v", err)
	}
	if err := os.MkdirAll(p.Cache, 0700); err != nil {
		return fail(1, "%v", err)
	}
	scratch, err := os.MkdirTemp(p.Cache, ".portable-restore-*")
	if err != nil {
		return fail(1, "%v", err)
	}
	defer os.RemoveAll(scratch)

	ext, err := portablebackup.ExtractAndValidate(context.Background(), zipPath, scratch, portablebackup.ExtractOptions{
		ExpectedApp: "sites",
		MaxBytes:    portablebackup.DefaultMaxBytes,
		ValidateDB: func(dbPath string) error {
			return appconfig.Runtime.CheckDatabase(dbPath, dbPath)
		},
	})
	if err != nil {
		return fail(1, "%v", err)
	}

	ownerEmail := a.flags["owner-email"]
	localMode := ownerEmail == ""
	if localMode {
		ownerEmail = appconfig.Identity.LocalAccountEmail
	}
	unpublishAll := a.bools["unpublish-all"]
	if err := sitesruntime.ReconcileRestoredOwner(context.Background(), ext.DBPath, ownerEmail, localMode); err != nil {
		return fail(1, "%v", err)
	}

	prevDir, err := os.MkdirTemp(p.Cache, ".before-restore-")
	if err != nil {
		return fail(1, "%v", err)
	}
	if _, err := os.Stat(p.DB); err == nil {
		if err := atomicfile.CopyFile(p.DB, filepath.Join(prevDir, filepath.Base(p.DB))); err != nil {
			return fail(1, "preserve previous database: %v", err)
		}
	}
	if _, err := os.Stat(p.LiveDir()); err == nil {
		if err := atomicfile.RenameRetry(p.LiveDir(), filepath.Join(prevDir, "live")); err != nil {
			return fail(1, "preserve previous working copy: %v", err)
		}
	}
	storageDst := p.StorageDir()
	if _, err := os.Stat(storageDst); err == nil {
		if err := atomicfile.RenameRetry(storageDst, filepath.Join(prevDir, "storage")); err != nil {
			return fail(1, "preserve previous storage: %v", err)
		}
	}

	if err := atomicfile.CopyFile(ext.DBPath, p.DB); err != nil {
		return fail(1, "install restored database: %v", err)
	}
	storageSrc := filepath.Join(ext.LocalDir, "storage")
	if st, err := os.Stat(storageSrc); err == nil && st.IsDir() {
		if err := copyDirTree(storageSrc, storageDst); err != nil {
			return fail(1, "install restored storage: %v", err)
		}
	}

	Print(map[string]any{
		"restored":      zipPath,
		"db":            p.DB,
		"format":        ext.Manifest.Format,
		"app":           ext.Manifest.App,
		"version":       ext.Manifest.Version,
		"owner_email":   ownerEmail,
		"unpublish_all": unpublishAll,
		"previous":      prevDir,
	}, pretty)
	return nil
}

func copyDirTree(src, dst string) error {
	return filepath.WalkDir(src, func(cur string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, cur)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		return atomicfile.CopyFile(cur, target)
	})
}
