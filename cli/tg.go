// Package tg is the code behind the `tg` command line tool.
//
//	tg login                          save the API address and token (token from stdin or TG_TOKEN)
//	tg policy apply <file|dir>        add a version of each policy file (unchanged files do nothing)
//	tg policy list
//	tg publish -project P -env E [-enforce a,b] [-unenforce c]
//	tg keys create -project P -env E -name NAME
//	tg keys list -project P -env E
//	tg keys revoke <id>
//	tg rollout start|list|status|impact|pause|resume|rollback|promote
//	tg tail -project P -env E [-agent A] [-tool T] [-outcome O] [-mode M] [-n 20] [-once]
package tg

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Name is the component name, used by tests and version output.
const Name = "cli"

// Version is set at build time. Until a release exists it says so.
var Version = "development"

// Env is where the CLI reads settings and writes output. Tests replace it.
type Env struct {
	Stdin    io.Reader
	Stdout   io.Writer
	Stderr   io.Writer
	Getenv   func(string) string
	Now      func() time.Time
	Client   *http.Client
	Sleep    func(context.Context, time.Duration)
	ConfigAt string // path of the config file; empty means the default place
}

// DefaultEnv is the real environment.
func DefaultEnv() Env {
	return Env{
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Getenv: os.Getenv, Now: time.Now,
		Client: &http.Client{Timeout: 30 * time.Second},
		Sleep: func(ctx context.Context, d time.Duration) {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		},
	}
}

type config struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func (e Env) configPath() (string, error) {
	if e.ConfigAt != "" {
		return e.ConfigAt, nil
	}
	if p := e.Getenv("TG_CONFIG"); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "tollgate", "config.json"), nil
}

func (e Env) loadConfig() (config, error) {
	var c config
	c.URL, c.Token = e.Getenv("TG_URL"), e.Getenv("TG_TOKEN")
	if c.URL != "" && c.Token != "" {
		return c, nil
	}
	p, err := e.configPath()
	if err != nil {
		return c, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return c, errors.New("not logged in. Run: tg login --url http://localhost:8080  (the token comes from stdin or TG_TOKEN)")
	}
	var saved config
	if err := json.Unmarshal(raw, &saved); err != nil {
		return c, fmt.Errorf("the saved login is damaged: %w. Run tg login again", err)
	}
	if c.URL == "" {
		c.URL = saved.URL
	}
	if c.Token == "" {
		c.Token = saved.Token
	}
	return c, nil
}

// Run runs the CLI with the given arguments (without the program name) and returns the exit code.
func Run(args []string, e Env) int {
	if err := run(args, e); err != nil {
		var ue usageError
		if errors.As(err, &ue) {
			fmt.Fprintln(e.Stderr, "tg:", ue.Error())
			fmt.Fprintln(e.Stderr, "Run `tg help` for the commands.")
			return 2
		}
		fmt.Fprintln(e.Stderr, "tg:", err)
		return 1
	}
	return 0
}

type usageError string

func (u usageError) Error() string { return string(u) }

const help = `tg controls Tollgate.

  tg login --url URL                 save the address and token (token on stdin, or set TG_TOKEN)
  tg policy apply FILE|DIR           add a version of each policy file
  tg policy list                     list rules and their latest version
  tg publish -project P -env E       send the rules to an environment (rules start watched only)
        [-enforce a,b]               start enforcing these rules at their latest version
        [-unenforce c]               stop enforcing these rules
  tg keys create -project P -env E -name NAME    make an SDK key (shown once)
  tg keys list -project P -env E
  tg keys revoke ID
  tg rollout start -rule K -version N -env E [-steps shadow,1,5,100]   roll a version out in steps
  tg rollout impact ID             which calls the new version would decide differently
  tg rollout list -env E | status|pause|resume|rollback|promote ID
  tg tail -project P -env E          show decisions as they happen (-once to show and exit)
  tg version
`

func run(args []string, e Env) error {
	if len(args) == 0 {
		fmt.Fprint(e.Stdout, help)
		return nil
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(e.Stdout, help)
		return nil
	case "version":
		fmt.Fprintln(e.Stdout, "tg", Version)
		return nil
	case "login":
		return cmdLogin(args[1:], e)
	case "policy":
		if len(args) < 2 {
			return usageError("policy needs a subcommand: apply or list")
		}
		switch args[1] {
		case "apply":
			return cmdApply(args[2:], e)
		case "list":
			return cmdList(args[2:], e)
		}
		return usageError("unknown policy command " + args[1])
	case "publish":
		return cmdPublish(args[1:], e)
	case "keys":
		if len(args) < 2 {
			return usageError("keys needs a subcommand: create, list or revoke")
		}
		switch args[1] {
		case "create":
			return cmdKeyCreate(args[2:], e)
		case "list":
			return cmdKeyList(args[2:], e)
		case "revoke":
			return cmdKeyRevoke(args[2:], e)
		}
		return usageError("unknown keys command " + args[1])
	case "rollout":
		return cmdRollout(args[1:], e)
	case "tail":
		return cmdTail(args[1:], e)
	}
	return usageError("unknown command " + args[0])
}

func newFlags(name string, e Env) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return usageError(err.Error())
	}
	return nil
}

// api is a small client for policy-api.
type api struct {
	base  string
	token string
	e     Env
}

func (e Env) api() (*api, error) {
	c, err := e.loadConfig()
	if err != nil {
		return nil, err
	}
	return &api{base: strings.TrimRight(c.URL, "/"), token: c.Token, e: e}, nil
}

type apiError struct {
	Status  int
	Code    string
	Message string
	Details json.RawMessage
}

func (a apiError) Error() string {
	msg := a.Message
	if a.Code == "INVALID_POLICY" && len(a.Details) > 0 {
		var d struct {
			Issues []struct {
				Line     int
				Severity string
				Message  string
			}
		}
		if json.Unmarshal(a.Details, &d) == nil && len(d.Issues) > 0 {
			var b strings.Builder
			b.WriteString(msg)
			for _, i := range d.Issues {
				if i.Line > 0 {
					fmt.Fprintf(&b, "\n  line %d: %s (%s)", i.Line, i.Message, i.Severity)
				} else {
					fmt.Fprintf(&b, "\n  %s (%s)", i.Message, i.Severity)
				}
			}
			msg = b.String()
		}
	}
	if msg == "" {
		msg = fmt.Sprintf("the server answered %d", a.Status)
	}
	return msg
}

func (a *api) do(method, path string, body any, idem string, out any) (int, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, a.base+path, rd)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idem != "" {
		req.Header.Set("Idempotency-Key", idem)
	}
	res, err := a.e.Client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("cannot reach %s: %w", a.base, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if res.StatusCode >= 300 {
		var ae struct {
			Code    string          `json:"code"`
			Message string          `json:"message"`
			Details json.RawMessage `json:"details"`
		}
		_ = json.Unmarshal(raw, &ae)
		return res.StatusCode, apiError{Status: res.StatusCode, Code: ae.Code, Message: ae.Message, Details: ae.Details}
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return res.StatusCode, fmt.Errorf("could not read the server's answer: %w", err)
		}
	}
	return res.StatusCode, nil
}

func cmdLogin(args []string, e Env) error {
	fs := newFlags("login", e)
	u := fs.String("url", "", "address of policy-api")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *u == "" {
		return usageError("login needs --url, for example http://localhost:8080")
	}
	parsed, err := url.Parse(*u)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return usageError("--url must look like http://host:port")
	}
	token := e.Getenv("TG_TOKEN")
	if token == "" {
		line, _ := bufio.NewReader(e.Stdin).ReadString('\n')
		token = strings.TrimSpace(line)
	}
	if token == "" {
		return usageError("no token given. Pipe it in, or set TG_TOKEN. It is not accepted as a flag, so it stays out of your shell history")
	}
	a := &api{base: strings.TrimRight(*u, "/"), token: token, e: e}
	if _, err := a.do("GET", "/v1/policies", nil, "", nil); err != nil {
		return fmt.Errorf("login failed: %w", err)
	}
	p, err := e.configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(config{URL: a.base, Token: token})
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return err
	}
	fmt.Fprintf(e.Stdout, "Logged in to %s. Saved to %s\n", a.base, p)
	return nil
}

func policyFiles(path string) ([]string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return []string{path}, nil
	}
	var files []string
	err = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && (strings.HasSuffix(p, ".yaml") || strings.HasSuffix(p, ".yml")) {
			files = append(files, p)
		}
		return nil
	})
	sort.Strings(files)
	return files, err
}

func cmdApply(args []string, e Env) error {
	fs := newFlags("apply", e)
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usageError("policy apply needs one file or directory")
	}
	files, err := policyFiles(fs.Arg(0))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return errors.New("no .yaml or .yml files found")
	}
	a, err := e.api()
	if err != nil {
		return err
	}
	failed := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var v struct {
			Key     string `json:"key"`
			Version int    `json:"version"`
			Created bool   `json:"created"`
		}
		// A fresh key per request only guards against a network retry. Applying an unchanged file is
		// answered "unchanged" by the server, which compares content itself.
		_, err = a.do("POST", "/v1/policies", map[string]string{"spec": string(raw)}, newKey(), &v)
		switch {
		case err != nil:
			failed++
			fmt.Fprintf(e.Stderr, "%s: %v\n", f, err)
		case v.Created:
			fmt.Fprintf(e.Stdout, "%s: %s is now version %d\n", f, v.Key, v.Version)
		default:
			fmt.Fprintf(e.Stdout, "%s: %s unchanged (version %d)\n", f, v.Key, v.Version)
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d files failed", failed, len(files))
	}
	return nil
}

func cmdList(args []string, e Env) error {
	fs := newFlags("list", e)
	if err := parse(fs, args); err != nil {
		return err
	}
	a, err := e.api()
	if err != nil {
		return err
	}
	var out struct {
		Items []struct {
			Key           string `json:"key"`
			Project       string `json:"project"`
			Type          string `json:"type"`
			LatestVersion int    `json:"latestVersion"`
		} `json:"items"`
	}
	if _, err := a.do("GET", "/v1/policies", nil, "", &out); err != nil {
		return err
	}
	if len(out.Items) == 0 {
		fmt.Fprintln(e.Stdout, "No rules yet. Add one with: tg policy apply FILE")
		return nil
	}
	for _, i := range out.Items {
		fmt.Fprintf(e.Stdout, "%-32s %-16s %-16s v%d\n", i.Key, i.Project, i.Type, i.LatestVersion)
	}
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func cmdPublish(args []string, e Env) error {
	fs := newFlags("publish", e)
	project := fs.String("project", "", "project name")
	env := fs.String("env", "", "environment: dev, staging or prod")
	enforce := fs.String("enforce", "", "comma separated rule keys to start enforcing")
	unenforce := fs.String("unenforce", "", "comma separated rule keys to stop enforcing")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *project == "" || *env == "" {
		return usageError("publish needs -project and -env")
	}
	a, err := e.api()
	if err != nil {
		return err
	}
	body := map[string][]string{"enforce": splitList(*enforce), "unenforce": splitList(*unenforce)}
	var out struct {
		Version   int64 `json:"version"`
		Rules     int   `json:"rules"`
		Enforced  int   `json:"enforced"`
		Shadow    int   `json:"shadow"`
		Unchanged bool  `json:"unchanged"`
	}
	if _, err := a.do("POST", "/v1/projects/"+url.PathEscape(*project)+"/environments/"+url.PathEscape(*env)+"/publish", body, "", &out); err != nil {
		return err
	}
	if out.Unchanged {
		fmt.Fprintf(e.Stdout, "Nothing changed. %s/%s stays at bundle version %d.\n", *project, *env, out.Version)
		return nil
	}
	fmt.Fprintf(e.Stdout, "Published %s/%s as bundle version %d: %d rules, %d enforced, %d only watched.\n", *project, *env, out.Version, out.Rules, out.Enforced, out.Shadow)
	return nil
}

func cmdKeyCreate(args []string, e Env) error {
	fs := newFlags("keys create", e)
	project := fs.String("project", "", "project name")
	env := fs.String("env", "", "environment")
	name := fs.String("name", "", "what the key is for, such as checkout-gateway")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *project == "" || *env == "" || *name == "" {
		return usageError("keys create needs -project, -env and -name")
	}
	a, err := e.api()
	if err != nil {
		return err
	}
	var out struct {
		ID            string `json:"id"`
		Prefix        string `json:"prefix"`
		Secret        string `json:"secret"`
		TenantID      string `json:"tenantId"`
		EnvironmentID string `json:"environmentId"`
	}
	if _, err := a.do("POST", "/v1/projects/"+url.PathEscape(*project)+"/environments/"+url.PathEscape(*env)+"/keys", map[string]string{"name": *name}, "", &out); err != nil {
		return err
	}
	fmt.Fprintf(e.Stdout, "SDK key created. Copy the secret now: it is not shown again.\n\n")
	fmt.Fprintf(e.Stdout, "  TG_SDK_KEY=%s\n  tenant id:      %s\n  environment id: %s\n  key id:         %s\n", out.Secret, out.TenantID, out.EnvironmentID, out.ID)
	return nil
}

func cmdKeyList(args []string, e Env) error {
	fs := newFlags("keys list", e)
	project := fs.String("project", "", "project name")
	env := fs.String("env", "", "environment")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *project == "" || *env == "" {
		return usageError("keys list needs -project and -env")
	}
	a, err := e.api()
	if err != nil {
		return err
	}
	var out struct {
		Items []struct {
			ID        string  `json:"id"`
			Name      string  `json:"name"`
			Prefix    string  `json:"prefix"`
			RevokedAt *string `json:"revokedAt"`
		} `json:"items"`
	}
	if _, err := a.do("GET", "/v1/projects/"+url.PathEscape(*project)+"/environments/"+url.PathEscape(*env)+"/keys", nil, "", &out); err != nil {
		return err
	}
	for _, k := range out.Items {
		state := "active"
		if k.RevokedAt != nil {
			state = "revoked"
		}
		fmt.Fprintf(e.Stdout, "%s  %-14s %-24s %s\n", k.ID, k.Prefix+"...", k.Name, state)
	}
	if len(out.Items) == 0 {
		fmt.Fprintln(e.Stdout, "No keys yet.")
	}
	return nil
}

func cmdKeyRevoke(args []string, e Env) error {
	fs := newFlags("keys revoke", e)
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usageError("keys revoke needs the key id")
	}
	a, err := e.api()
	if err != nil {
		return err
	}
	if _, err := a.do("POST", "/v1/keys/"+url.PathEscape(fs.Arg(0))+"/revoke", nil, "", nil); err != nil {
		return err
	}
	fmt.Fprintln(e.Stdout, "Key revoked. Relays stop accepting it within about 30 seconds.")
	return nil
}

type decisionRow struct {
	ID        int64     `json:"id"`
	Time      time.Time `json:"time"`
	AgentID   string    `json:"agentId"`
	Tool      string    `json:"tool"`
	Phase     string    `json:"phase"`
	Rule      string    `json:"rule"`
	Version   int       `json:"version"`
	Mode      string    `json:"mode"`
	Outcome   string    `json:"outcome"`
	Reason    string    `json:"reason"`
	LatencyUS int64     `json:"latencyUs"`
}

// printable removes control characters, so a tool name cannot move the cursor or clear the screen.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == 0x2028 || r == 0x2029 {
			return -1
		}
		return r
	}, s)
}

func (d decisionRow) line() string {
	mode := ""
	if d.Mode == "shadow" {
		mode = "  (shadow: not enforced)"
	}
	reason := d.Reason
	if reason == "" {
		reason = "-"
	}
	return fmt.Sprintf("%s  %-8s %-16s %-28s %-10s %-30s %s%s",
		d.Time.Local().Format("15:04:05"), strings.ToUpper(printable(d.Outcome)), printable(d.Tool), printable(fmt.Sprintf("%s@%d", d.Rule, d.Version)), printable(d.Phase), printable(d.AgentID), printable(reason), mode)
}

// overlap is how many ids tail looks back on each poll to catch rows that were committed late.
const overlap = 200

func cmdTail(args []string, e Env) error {
	fs := newFlags("tail", e)
	project := fs.String("project", "", "project name")
	env := fs.String("env", "", "environment")
	agent := fs.String("agent", "", "only this agent")
	tool := fs.String("tool", "", "only this tool")
	outcome := fs.String("outcome", "", "only allow, deny, redact or escalate")
	mode := fs.String("mode", "", "only enforce or shadow")
	n := fs.Int("n", 20, "how many recent decisions to show first")
	once := fs.Bool("once", false, "show the recent decisions and exit")
	every := fs.Duration("every", time.Second, "how often to look for new decisions")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *project == "" || *env == "" {
		return usageError("tail needs -project and -env")
	}
	if *n < 1 || *n > 500 {
		return usageError("-n must be 1 to 500")
	}
	a, err := e.api()
	if err != nil {
		return err
	}
	q := func(extra url.Values) string {
		v := url.Values{"project": {*project}, "env": {*env}}
		for k, val := range map[string]string{"agent": *agent, "tool": *tool, "outcome": *outcome, "mode": *mode} {
			if val != "" {
				v.Set(k, val)
			}
		}
		for k, val := range extra {
			v[k] = val
		}
		return "/v1/decisions?" + v.Encode()
	}

	var recent struct {
		Items []decisionRow `json:"items"`
	}
	if _, err := a.do("GET", q(url.Values{"limit": {fmt.Sprint(*n)}}), nil, "", &recent); err != nil {
		return err
	}
	var last int64
	seen := map[int64]bool{}
	for i := len(recent.Items) - 1; i >= 0; i-- { // the API is newest first; show oldest first
		fmt.Fprintln(e.Stdout, recent.Items[i].line())
		seen[recent.Items[i].ID] = true
	}
	if len(recent.Items) > 0 {
		last = recent.Items[0].ID
	} else if *once {
		fmt.Fprintln(e.Stdout, "No decisions yet.")
	}
	if *once {
		return nil
	}

	// The newest id we saw may be filtered out by the other filters, so ask for rows after it without losing our place.
	ctx, stop := notifyContext()
	defer stop()
	for ctx.Err() == nil {
		e.Sleep(ctx, *every)
		if ctx.Err() != nil {
			return nil
		}
		var more struct {
			Items []decisionRow `json:"items"`
		}
		// Ids are handed out before a row is committed, so a row with a lower id can appear after a higher one.
		// Look a little way back and skip what has already been shown, so a late row is not lost.
		from := max(0, last-overlap)
		if _, err := a.do("GET", q(url.Values{"after_id": {fmt.Sprint(from)}, "limit": {"500"}}), nil, "", &more); err != nil {
			fmt.Fprintln(e.Stderr, "tg: still trying:", err)
			continue
		}
		for _, d := range more.Items {
			if seen[d.ID] {
				continue
			}
			seen[d.ID] = true
			fmt.Fprintln(e.Stdout, d.line())
			if d.ID > last {
				last = d.ID
			}
		}
		for id := range seen { // keep the memory small
			if id < last-2*overlap {
				delete(seen, id)
			}
		}
	}
	return nil
}

func newKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "tg-" + hex.EncodeToString(b)
}
