package client

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/pocketcontext-labs/pocketcontext-core/appserver"
	"github.com/pocketcontext-labs/pocketcontext-core/wakewatch"
	"github.com/pocketcontext-labs/pocketcontext-sites/internal/appconfig"
)

func buildSitesWatchOptions(a *args, base, token string, streamHTTP *http.Client) (wakewatch.Options, error) {
	if err := a.need(0, "watch [--db PATH | --url URL] [--wake-token TOKEN] [--topic FORM_ID] [--runner claude|codex|agy|tmux|exec] [--mcp-server NAME] [--cmd CMD] [--cwd DIR] [--codex-thread ID] [--tmux-target PANE] [--allow-all] [--dry-run] [--once]"); err != nil {
		return wakewatch.Options{}, err
	}
	if token == "" {
		token = strings.TrimSpace(a.flags["wake-token"])
	}
	if token == "" {
		token = strings.TrimSpace(os.Getenv(appconfig.Identity.EnvPrefix + "_WAKE_TOKEN"))
	}
	if token == "" {
		token = strings.TrimSpace(os.Getenv("POCKETCONTEXT_WAKE_TOKEN"))
	}

	var topics []string
	if raw := strings.TrimSpace(a.flags["topic"]); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(part); t != "" {
				topics = append(topics, t)
			}
		}
	}

	runner := strings.TrimSpace(a.flags["runner"])
	if runner == "" {
		if strings.TrimSpace(a.flags["cmd"]) != "" {
			runner = "exec"
		} else if strings.TrimSpace(a.flags["tmux-target"]) != "" {
			runner = "tmux"
		} else {
			runner = "claude"
		}
	}
	mcpServer := strings.TrimSpace(a.flags["mcp-server"])
	if mcpServer == "" {
		mcpServer = "sites"
	}

	target := wakewatch.Target{
		Runner:          runner,
		Cmd:             strings.TrimSpace(a.flags["cmd"]),
		Cwd:             strings.TrimSpace(a.flags["cwd"]),
		MCPServer:       mcpServer,
		AllowAll:        a.bools["allow-all"],
		CodexThread:     strings.TrimSpace(a.flags["codex-thread"]),
		TmuxTarget:      strings.TrimSpace(a.flags["tmux-target"]),
		AgyProject:      strings.TrimSpace(a.flags["agy-project"]),
		AgyConversation: strings.TrimSpace(a.flags["agy-conversation"]),
		AgyMode:         strings.TrimSpace(a.flags["agy-mode"]),
	}
	if err := wakewatch.ValidateTarget(target); err != nil {
		return wakewatch.Options{}, fail(2, "%v", err)
	}

	return wakewatch.Options{
		BaseURL:    base,
		WakeToken:  token,
		Topics:     topics,
		HTTPClient: streamHTTP,
		Target:     target,
		DryRun:     a.bools["dry-run"],
		Once:       a.bools["once"],
		EnvPrefix:  appconfig.Identity.EnvPrefix,
		BuildPrompt: func(ev wakewatch.DoorbellEvent) string {
			if ev.Topic != "" {
				return fmt.Sprintf("A visitor just submitted contact form %s on PocketContext Sites (%s). Use sites_read (submissions.list with status=\"unread\") to inspect the new message and triage or respond appropriately.", ev.Topic, base)
			}
			return fmt.Sprintf("A visitor just submitted a contact form on PocketContext Sites (%s). Use sites_read (submissions.list with status=\"unread\") to inspect the new message and triage or respond appropriately.", base)
		},
	}, nil
}

func runWatchLocal(p *appserver.Project, a *args) error {
	c, err := New(p)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(a.flags["wake-token"])
	if token == "" {
		body := map[string]any{}
		if raw := strings.TrimSpace(a.flags["topic"]); raw != "" {
			body["topics"] = strings.Split(raw, ",")
		}
		res, err := c.Must("POST", "/api/sites/wake-token", body)
		if err != nil {
			return fmt.Errorf("minting wake token: %w", err)
		}
		if m, ok := res.(map[string]any); ok {
			token, _ = m["token"].(string)
		}
		if token == "" {
			return fail(1, "server returned no wake token")
		}
	}
	streamHTTP := *c.http
	streamHTTP.Timeout = 0
	opts, err := buildSitesWatchOptions(a, c.Base, token, &streamHTTP)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return wakewatch.Run(ctx, opts)
}

func runWatchRemote(rawBase string, a *args) error {
	base, err := wakewatch.NormalizeURL(rawBase)
	if err != nil {
		return fail(2, "%v", err)
	}
	opts, err := buildSitesWatchOptions(a, base, "", nil)
	if err != nil {
		return err
	}
	if opts.WakeToken == "" {
		return fail(2, "watch with --url needs --wake-token TOKEN (or POCKETCONTEXT_SITES_WAKE_TOKEN), copied from Sites → Connect")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return wakewatch.Run(ctx, opts)
}
