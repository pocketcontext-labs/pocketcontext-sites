//go:build linux && sites_drop

package client

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
	"github.com/pocketcontext-labs/pocketcontext-core/portablebackup"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/dropfiles"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/sitesruntime"
)

type dropAssetBackend struct {
	objects dropfiles.Objects
}

func (b *dropAssetBackend) Put(ctx context.Context, sha256Hex string, data []byte) error {
	return b.objects.Put(ctx, sha256Hex, int64(len(data)), bytes.NewReader(data))
}

func (b *dropAssetBackend) Get(ctx context.Context, sha256Hex string) ([]byte, error) {
	rc, err := b.objects.Get(ctx, sha256Hex)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, sitesruntime.MaxAssetBytes+1))
}

func attachDropAssets(_ context.Context, app core.App, p *appserver.Project, _ string) error {
	objects, err := dropfiles.FromEnvironment()
	if err != nil {
		return err
	}
	if objects == nil {
		return nil
	}
	sitesruntime.SetAssetRemoteBackend(app, &dropAssetBackend{objects: objects})
	sitesruntime.SetPortableBackupExtraAssets(app, func(ctx context.Context, app core.App, _, projectDir string) ([]portablebackup.ExtraFile, func(), error) {
		recs, err := app.FindRecordsByFilter("link_assets", "archived_at = ''", "", 10000, 0)
		if err != nil {
			return nil, nil, err
		}
		tmpDir, err := os.MkdirTemp(p.Cache, ".drop-backup-assets-")
		if err != nil {
			return nil, nil, err
		}
		cleanup := func() { _ = os.RemoveAll(tmpDir) }
		var extra []portablebackup.ExtraFile
		for _, rec := range recs {
			key := rec.GetString("storage_key")
			sha := rec.GetString("sha256")
			localPath := filepath.Join(projectDir, "storage", filepath.FromSlash(key))
			if _, err := os.Stat(localPath); err == nil {
				continue
			}
			rc, err := objects.Get(ctx, sha)
			if err != nil {
				cleanup()
				return nil, nil, err
			}
			dst := filepath.Join(tmpDir, rec.Id+"-"+sha)
			data, err := io.ReadAll(io.LimitReader(rc, sitesruntime.MaxAssetBytes+1))
			_ = rc.Close()
			if err != nil {
				cleanup()
				return nil, nil, err
			}
			if err := os.WriteFile(dst, data, 0600); err != nil {
				cleanup()
				return nil, nil, err
			}
			extra = append(extra, portablebackup.ExtraFile{
				ZipPath:    "storage/" + key,
				SourcePath: dst,
				StoreOnly:  true,
			})
		}
		return extra, cleanup, nil
	})
	return nil
}
