package sitesruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
	"github.com/pocketcontext-labs/pocketcontext-core/wakestream"
	"github.com/pocketcontext-labs/pocketcontext-core/wakewebhook"
)

const portableBackupProjectStore = "sites.portable.project"

// Register wires all PocketContext Sites routes (custom-domain static site & /_s/* guard,
// analytics engine + RAM buffer, studio read/write APIs, media uploads, one-time upload links,
// internal flush hook for Drop suspend/terminate, and portable backup) onto PocketBase.
func Register(app core.App, ctx appserver.RegisterContext) error {
	projectDir := filepath.Dir(ctx.Project.DB)
	app.Store().Set(portableBackupProjectStore, ctx.Project)

	wakeBroker := wakestream.New(wakestream.Config{
		KeyPath:        filepath.Join(ctx.Project.Cache, "sites-wake.key"),
		IsCustomDomain: IsCustomDomainRequest,
	})
	wakeBroker.Attach(app)

	wakeHook := wakewebhook.New(wakewebhook.Config{
		StorePath: filepath.Join(ctx.Project.Cache, "sites-wake-webhook.json"),
		AppName:   "sites",
	})
	wakeHook.Attach(app)

	app.OnServe().BindFunc(func(e *core.ServeEvent) error {
		eng := NewAnalyticsEngine(e.App)
		e.App.Store().Set(analyticsEngineStoreKey, eng)
		e.App.OnTerminate().BindFunc(func(te *core.TerminateEvent) error {
			eng.Stop()
			return te.Next()
		})

		bindCustomDomainGuard(e, projectDir)
		registerAuthenticatedRoutes(e, projectDir)
		if err := wakeBroker.RegisterRoutes(e, "/api/sites"); err != nil {
			return err
		}
		if err := wakeHook.RegisterRoutes(e, "/api/sites"); err != nil {
			return err
		}
		registerMediaAndUploadRoutes(e, projectDir)
		registerPortableBackupRoute(e)
		registerInternalFlushRoute(e)
		return e.Next()
	})
	return nil
}

func registerInternalFlushRoute(e *core.ServeEvent) {
	// Used by the Drop supervisor on suspend/terminate hooks (loopback + shared env token)
	// so buffered analytics events commit to SQLite BEFORE Litestream syncs to S3.
	e.Router.POST("/internal/sites/flush-analytics", func(re *core.RequestEvent) error {
		secret := strings.TrimSpace(os.Getenv("POCKETCONTEXT_SITES_FLUSH_SECRET"))
		if secret == "" || re.Request.Header.Get("X-Sites-Flush-Secret") != secret {
			return re.NotFoundError("Not found.", nil)
		}
		if eng := getAnalyticsEngine(re.App); eng != nil {
			ctx, cancel := context.WithTimeout(re.Request.Context(), 3*time.Second)
			defer cancel()
			if err := eng.FlushNow(ctx); err != nil {
				return re.InternalServerError("Flush failed.", err)
			}
		}
		return re.JSON(http.StatusOK, map[string]any{"ok": true})
	})
}

func registerAuthenticatedRoutes(e *core.ServeEvent, projectDir string) {
	e.Router.POST("/api/sites/read", func(re *core.RequestEvent) error {
		re.Response.Header().Set("Cache-Control", "no-store")
		var req struct {
			Op    string         `json:"op"`
			Input map[string]any `json:"input"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(re.Response, re.Request.Body, 1<<20)).Decode(&req); err != nil {
			return re.BadRequestError("Invalid JSON request.", err)
		}
		if req.Input == nil {
			req.Input = map[string]any{}
		}
		out, err := handleRead(re.App, re.Request, projectDir, strings.TrimSpace(req.Op), req.Input)
		if err != nil {
			return writeAPIError(re, err)
		}
		return re.JSON(http.StatusOK, out)
	}).Bind(apis.RequireAuth("users"))

	writeHandler := func(actor string) func(*core.RequestEvent) error {
		return func(re *core.RequestEvent) error {
			re.Response.Header().Set("Cache-Control", "no-store")
			var req struct {
				Op             string         `json:"op"`
				Input          map[string]any `json:"input"`
				IdempotencyKey string         `json:"idempotency_key"`
				ReportedAgent  string         `json:"reported_agent"`
			}
			// Allow up to 4 MiB JSON wrapper for 2 MiB inline publish payloads.
			if err := json.NewDecoder(http.MaxBytesReader(re.Response, re.Request.Body, 4<<20)).Decode(&req); err != nil {
				return re.BadRequestError("Invalid JSON request.", err)
			}
			if req.Input == nil {
				req.Input = map[string]any{}
			}
			out, err := handleWrite(re.App, re.Request, projectDir, strings.TrimSpace(req.Op), req.Input, actor, req.ReportedAgent, req.IdempotencyKey)
			if err != nil {
				return writeAPIError(re, err)
			}
			return re.JSON(http.StatusOK, out)
		}
	}

	e.Router.POST("/api/sites/write", writeHandler("owner")).Bind(apis.RequireAuth("users"))
	e.Router.POST("/api/sites/agent-write", writeHandler("agent")).Bind(apis.RequireAuth("users"))
}

func writeAPIError(re *core.RequestEvent, err error) error {
	var ae *apiError
	if errors.As(err, &ae) {
		return re.Error(ae.Status, ae.Message, nil)
	}
	return re.InternalServerError("Request failed.", err)
}
