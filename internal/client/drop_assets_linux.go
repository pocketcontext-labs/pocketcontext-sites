//go:build linux && sites_drop

package client

import (
	"bytes"
	"context"
	"io"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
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
	return io.ReadAll(io.LimitReader(rc, sitesruntime.MaxSingleFileBytes+1))
}

func attachDropAssets(_ context.Context, app core.App, _ *appserver.Project, _ string) error {
	objects, err := dropfiles.FromEnvironment()
	if err != nil {
		return err
	}
	if objects == nil {
		return nil
	}
	sitesruntime.SetAssetRemoteBackend(app, &dropAssetBackend{objects: objects})
	return nil
}
