package client

import (
	"fmt"
	"strings"
)

// helpEntry is the text of `help COMMAND` and `COMMAND --help`.
type helpEntry struct{ usage, text, example string }

// commandHelp has one entry for every command in the dispatch table of run
// and for the commands handled before it (help, version).
var commandHelp = map[string]helpEntry{
	"help": {"help [COMMAND]",
		"Print the command overview, or the usage, description and an example of one command. `COMMAND --help` does the same.",
		"pocketcontext-sites help read"},
	"version": {"version", "Print the version and commit of this binary.", "pocketcontext-sites version"},

	"init": {"init [--port N] [--password-stdin]",
		"Create the project (database, storage/ and pocketcontext-sites.json) and its one account, asking for the reader password, then start the server. The account has no name or email to choose. An existing account keeps its password unless --password-stdin is given.",
		"printf '%s\\n' \"$PASSWORD\" | pocketcontext-sites init --password-stdin"},
	"ensure-running": {"ensure-running [--take-over]",
		"Start the server in the background unless it already runs for this database (alias: start). --take-over ignores a lease from another computer; use it only when that computer is off.",
		"pocketcontext-sites ensure-running"},
	"start": {"start [--take-over]", "Alias of ensure-running.", "pocketcontext-sites start"},
	"serve": {"serve [--take-over] [--ui-dev URL] [--preview-host HOST [--preview-addr IP:PORT]] | serve --headless --domain HOST [--acme-email EMAIL] [--mcp] [--hosted [--hosted-init | --hosted-restore]] [--ui-dev URL --public-ui-dev] [--dev-http-address IP:PORT] [--take-over]", "Run the server in the foreground until interrupted. With --preview-host HOST (local single-origin preview mode), a loopback preview listener (--preview-addr, default 127.0.0.1:8108) serves the published static site and /_s/* at / and the embedded Sites admin app at /_/ on HOST (for example behind a single Cloudflare Quick Tunnel), while keeping the local database and CLI active and leaving Drop production strictly 2-origin isolated. With --headless --domain HOST (public mode), the web app is served on HOST with native HTTPS on ports 443 and 80, and --mcp adds remote MCP with OAuth; local administration stays private. --hosted requires --headless --domain HOST --mcp, serves HTTP behind an HTTPS proxy, and uses email sign-in. --ui-dev http://127.0.0.1:5173 serves the reader through a loopback Vite development server; APIs and sign-in remain on this server. --public-ui-dev explicitly permits Vite development sources on the configured HTTPS domain with --headless and --ui-dev without relaxing API authorization; in hosted public development only, --dev-http-address accepts a loopback IP:PORT for a local HTTPS reverse proxy or Cloudflare Named Tunnel. These options are foreground-only and never saved in project configuration.", "pocketcontext-sites serve --preview-host example.trycloudflare.com"},
	"stop":  {"stop", "Write the database back to the synced folder and stop the server. Run it before switching computers.", "pocketcontext-sites stop"},
	"status": {"status",
		"Show paths, port, lease, write-back conflicts and whether the server runs. With --url: whether the server answers and whether you are signed in.",
		"pocketcontext-sites status"},
	"open": {"open [--no-browser] [--public]",
		"Open the reader signed in through a single-use link valid for 2 minutes. With --no-browser, print the link, e.g. to open it on a computer that uses --url. With --public, print a sign-in link for the public origin; the server must already run with --domain, and this never starts a server.",
		"pocketcontext-sites open --no-browser"},
	"flush": {"flush", "Write the database back to the synced folder now.", "pocketcontext-sites flush"},
	"recover": {"recover --keep local|synced",
		"Resolve unsaved local changes when the synced database also changed elsewhere: keep this computer's copy or the synced one. The other copy is kept beside it.",
		"pocketcontext-sites recover --keep synced"},
	"backup": {"backup --out FILE",
		"Create a portable drop-backup/v1 ZIP archive containing a scrubbed SQLite snapshot and active site blobs.",
		"pocketcontext-sites backup --out sites-backup.zip"},
	"restore": {"restore FILE [--owner-email EMAIL]",
		"Restore a portable drop-backup/v1 ZIP archive into this stopped project.",
		"pocketcontext-sites restore sites-backup.zip"},
	"password": {"password [--password-stdin]", "Change the reader password of the project's account.", "pocketcontext-sites password"},
	"login-code": {"login-code [--ttl SECONDS]",
		"Print a one-time sign-in code (single use, kept in server memory only, default 600 seconds, 30-600) for `login --url URL --code-stdin`.",
		"pocketcontext-sites login-code --ttl 120"},
	"skill": {"skill [--agent claude-code|codex|antigravity|all] [--dir DIR]",
		"Install the agent skill with this computer's binary path and database (or, with --url, the remote server). Agents whose configuration folder is missing are skipped.",
		"pocketcontext-sites skill --agent claude-code"},
	"login": {"login --url URL (--code-stdin | [--password-stdin])",
		"Sign in to a forwarded server, with a one-time code from `login-code` read from standard input, or with the reader password. Only a token is stored, in the private cache.",
		"printf '%s\\n' \"$CODE\" | pocketcontext-sites login --url http://127.0.0.1:8106 --code-stdin"},
	"logout": {"logout --url URL", "Forget the stored session for that server.", "pocketcontext-sites logout --url http://127.0.0.1:8106"},
	"tunnel": {"tunnel serve [--new-address] | tunnel forward (ADDRESS | --address-stdin) [--url URL]",
		"Carry the server's port between two computers through a private tailcat tunnel (WireGuard, bootstrapped through a public tailcat relay; no account, no administrator rights, nothing else to install). On the agent computer, `tunnel serve` exposes only the project's port, proxied to the server on 127.0.0.1, and prints the tunnel address. The address stays the same across restarts (its identity is kept in the private cache), and a running forward reconnects on its own; --new-address replaces it, after which the old address stops working. Anyone with the address can reach the port, so share it privately; PocketContext Sites still requires sign-in. On the person's computer, `tunnel forward` reads the address (preferably from standard input) and listens on the same loopback port as --url or POCKETCONTEXT_SITES_URL (default http://127.0.0.1:8106); a busy port is an error, never replaced by another. Both run in the foreground until interrupted; the forward never uses a local database.",
		"printf '%s\\n' \"$ADDRESS\" | pocketcontext-sites tunnel forward --address-stdin"},

	"whoami": {"whoami", "Show the ID of the project's account and the server URL, which proves the session works.", "pocketcontext-sites whoami"},
	"schema": {"schema", "Print the live SQL-readable schema: tables, columns and types, and the search indexes.", "pocketcontext-sites schema"},
	"sql": {"sql SQL|-",
		"Run one read-only SELECT over the readable tables (alias: query). Results are bounded: when `truncated` is true, select fewer columns or page with ORDER BY and LIMIT/OFFSET. `-` reads the query from standard input.",
		"pocketcontext-sites sql \"SELECT path, count(*) AS views FROM analytics_events WHERE event_type = 'pageview' GROUP BY path ORDER BY views DESC LIMIT 20\""},
	"query": {"query SQL|-", "Alias of sql.", "pocketcontext-sites query \"SELECT country, count(*) FROM analytics_events WHERE event_type = 'pageview' GROUP BY country\""},
	"read": {"read OP [JSON|-]",
		"Call a Sites read operation: workspace.info, release.list, release.get, file.get, media.list, redirects.list, analytics.summary, forms.list, submissions.list, submissions.get, events.list, or wake_webhook.get.",
		"pocketcontext-sites read workspace.info"},
	"write": {"write OP [JSON|-] [--idempotency-key KEY] [--agent NAME]",
		"Call a Sites write operation through /api/sites/agent-write: release.publish, release.create_draft, upload_link.create, release.activate, release.rollback, file.put, file.patch, media.update, media.archive, redirect.upsert, redirect.delete, form.create, form.update, form.test_alert, submission.update, settings.update, wake_webhook.update, or wake_webhook.test.",
		"pocketcontext-sites write file.put '{\"path\":\"/index.html\",\"content\":\"<h1>Hello</h1>\"}'"},
	"search": {"search TERMS [--index files|submissions|media] [--limit N] [--offset N --generation G]",
		"Full-text search across site files, contact submissions, or Media Library metadata (1-16 terms). Prints {\"query\", \"generation\", \"results\", \"hasMore\", \"nextOffset\"}.",
		"pocketcontext-sites search \"portfolio\" --index files --limit 10"},
	"watch": {"watch [--db PATH | --url URL] [--wake-token TOKEN] [--topic FORM_ID] [--runner claude|codex|agy|tmux|exec] [--mcp-server NAME] [--cmd CMD] [--cwd DIR] [--allow-all] [--dry-run] [--once]",
		"Listen on the zero-wake SSE doorbell (/.well-known/drop/wake) and invoke a local agent runner whenever a visitor submits a non-spam contact form, without polling or exposing a public webhook.",
		"pocketcontext-sites watch --url https://sites.example.store --wake-token \"$TOKEN\" --runner claude"},
}

// printHelp prints the help of one command, or the overview for "".
func printHelp(command string) error {
	if command == "" {
		fmt.Print(Usage)
		return nil
	}
	h, ok := commandHelp[command]
	if !ok {
		return fail(2, "unknown command %q; run `pocketcontext-sites help`", command)
	}
	fmt.Printf("usage: pocketcontext-sites %s\n\n%s\n\nExample:\n  %s\n", h.usage, wrap(h.text, 78), h.example)
	if command != "help" && command != "version" {
		fmt.Println("\nOptions for every command: --db PATH or --url URL, --pretty.")
	}
	return nil
}

// wrap folds each one-line paragraph at width; indented blocks stay as written.
func wrap(text string, width int) string {
	paragraphs := strings.Split(text, "\n\n")
	for i, p := range paragraphs {
		if strings.HasPrefix(p, " ") || strings.Contains(p, "\n") {
			continue
		}
		var lines []string
		line := ""
		for _, word := range strings.Fields(p) {
			if line != "" && len(line)+1+len(word) > width {
				lines, line = append(lines, line), ""
			}
			if line != "" {
				line += " "
			}
			line += word
		}
		paragraphs[i] = strings.Join(append(lines, line), "\n")
	}
	return strings.Join(paragraphs, "\n\n")
}

// wantsHelp reports whether the arguments ask for help (before any "--").
func wantsHelp(argv []string) bool {
	for _, arg := range argv {
		if arg == "--" {
			return false
		}
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

// helpTopic returns the command named after `help`, skipping global options.
func helpTopic(rest []string) (string, error) {
	a, err := parseArgs(rest, nil, nil)
	if err != nil {
		return "", err
	}
	if len(a.pos) > 1 {
		return "", fail(2, "usage: pocketcontext-sites help [COMMAND]")
	}
	if len(a.pos) == 0 {
		return "", nil
	}
	return strings.TrimSpace(a.pos[0]), nil
}
