package tg

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// rolloutView is the part of a rollout the command line shows.
type rolloutView struct {
	ID          string            `json:"id"`
	PolicyKey   string            `json:"policyKey"`
	Env         string            `json:"env"`
	Status      string            `json:"status"`
	FromVersion int               `json:"fromVersion"`
	ToVersion   int               `json:"toVersion"`
	StepIndex   int               `json:"stepIndex"`
	Steps       []json.RawMessage `json:"steps"`
	AgentsOnNew int               `json:"agentsOnNew"`
	AgentsTotal int               `json:"agentsTotal"`
	Gates       []struct {
		Metric string   `json:"metric"`
		Status string   `json:"status"`
		Value  *float64 `json:"value"`
		Limit  float64  `json:"limit"`
		Unit   string   `json:"unit"`
	} `json:"gates"`
}

func (r rolloutView) step() string {
	if r.StepIndex < 0 || r.StepIndex >= len(r.Steps) {
		return "-"
	}
	s := strings.Trim(string(r.Steps[r.StepIndex]), `"`)
	if _, err := strconv.Atoi(s); err == nil {
		return s + "%"
	}
	return s
}

func (r rolloutView) print(e Env) {
	fmt.Fprintf(e.Stdout, "%s  %s v%d -> v%d in %s: %s at %s (%d of %d agents on the new version)\n",
		r.ID, r.PolicyKey, r.FromVersion, r.ToVersion, r.Env, r.Status, r.step(), r.AgentsOnNew, r.AgentsTotal)
	for _, g := range r.Gates {
		v := "no data yet"
		if g.Value != nil {
			v = strconv.FormatFloat(*g.Value, 'f', -1, 64) + " " + g.Unit
		}
		fmt.Fprintf(e.Stdout, "  gate %-22s %-8s %s (limit %s %s)\n", g.Metric, g.Status, v, strconv.FormatFloat(g.Limit, 'f', -1, 64), g.Unit)
	}
}

// parseSteps turns "shadow,1,5,100" into the list the API takes: words stay words, numbers become numbers.
func parseSteps(s string) ([]any, error) {
	var out []any
	for _, p := range splitList(s) {
		if p == "shadow" {
			out = append(out, p)
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(p, "%"))
		if err != nil {
			return nil, usageError("a step is the word shadow or a percent from 1 to 100, not " + strconv.Quote(p))
		}
		out = append(out, n)
	}
	return out, nil
}

func cmdRollout(args []string, e Env) error {
	if len(args) == 0 {
		return usageError("rollout needs a subcommand: start, list, status, impact, pause, resume, rollback or promote")
	}
	switch args[0] {
	case "start":
		return cmdRolloutStart(args[1:], e)
	case "list":
		return cmdRolloutList(args[1:], e)
	case "impact":
		return cmdRolloutImpact(args[1:], e)
	case "status", "pause", "resume", "rollback", "promote":
		return cmdRolloutAct(args[0], args[1:], e)
	}
	return usageError("unknown rollout command " + args[0])
}

func cmdRolloutStart(args []string, e Env) error {
	fs := newFlags("rollout start", e)
	rule := fs.String("rule", "", "rule key")
	version := fs.Int("version", 0, "version to roll out")
	env := fs.String("env", "", "environment")
	steps := fs.String("steps", "", "steps such as shadow,1,5,100 (default: the ones in the rule)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *rule == "" || *version <= 0 || *env == "" {
		return usageError("rollout start needs -rule, -version and -env")
	}
	body := map[string]any{"policyKey": *rule, "version": *version, "env": *env}
	if *steps != "" {
		list, err := parseSteps(*steps)
		if err != nil {
			return err
		}
		body["steps"] = list
	}
	a, err := e.api()
	if err != nil {
		return err
	}
	var out rolloutView
	if _, err := a.do("POST", "/v1/rollouts", body, "", &out); err != nil {
		return err
	}
	fmt.Fprintln(e.Stdout, "Rollout started.")
	out.print(e)
	return nil
}

func cmdRolloutList(args []string, e Env) error {
	fs := newFlags("rollout list", e)
	env := fs.String("env", "", "environment")
	if err := parse(fs, args); err != nil {
		return err
	}
	if *env == "" {
		return usageError("rollout list needs -env")
	}
	a, err := e.api()
	if err != nil {
		return err
	}
	var out struct {
		Items []rolloutView `json:"items"`
	}
	if _, err := a.do("GET", "/v1/rollouts?env="+url.QueryEscape(*env), nil, "", &out); err != nil {
		return err
	}
	if len(out.Items) == 0 {
		fmt.Fprintln(e.Stdout, "No rollouts yet. Start one with: tg rollout start -rule KEY -version N -env E")
		return nil
	}
	for _, r := range out.Items {
		r.print(e)
	}
	return nil
}

func cmdRolloutAct(action string, args []string, e Env) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usageError("rollout " + action + " needs the rollout id")
	}
	a, err := e.api()
	if err != nil {
		return err
	}
	var out rolloutView
	id := url.PathEscape(args[0])
	if action == "status" {
		_, err = a.do("GET", "/v1/rollouts/"+id, nil, "", &out)
	} else {
		_, err = a.do("POST", "/v1/rollouts/"+id+":"+action, nil, "", &out)
	}
	if err != nil {
		return err
	}
	out.print(e)
	return nil
}

var outcomeWords = map[string]string{"allow": "allowed", "deny": "blocked", "redact": "hidden", "escalate": "needs approval"}

func outcomeWord(o string) string {
	if w, ok := outcomeWords[o]; ok {
		return w
	}
	return printable(o)
}

// cmdRolloutImpact says which calls the new version would treat differently.
func cmdRolloutImpact(args []string, e Env) error {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usageError("rollout impact needs the rollout id")
	}
	a, err := e.api()
	if err != nil {
		return err
	}
	var out struct {
		Compared     int `json:"compared"`
		Changed      int `json:"changed"`
		NewlyBlocked int `json:"newlyBlocked"`
		NewlyAllowed int `json:"newlyAllowed"`
		OtherChanges int `json:"otherChanges"`
		Groups       []struct {
			Agent       string `json:"agent"`
			Tool        string `json:"tool"`
			Phase       string `json:"phase"`
			OldDecision string `json:"oldDecision"`
			NewDecision string `json:"newDecision"`
			Calls       int    `json:"calls"`
		} `json:"groups"`
	}
	if _, err := a.do("GET", "/v1/rollouts/"+url.PathEscape(args[0])+"/impact", nil, "", &out); err != nil {
		return err
	}
	if out.Compared == 0 {
		fmt.Fprintln(e.Stdout, "No calls have been checked by both versions yet. This needs a shadow step that agents have used. Permission rules that share a tool with another permission rule cannot be compared yet.")
		return nil
	}
	fmt.Fprintf(e.Stdout, "%d calls checked by both versions, %d decided differently: %d newly blocked, %d newly allowed, %d other.\n",
		out.Compared, out.Changed, out.NewlyBlocked, out.NewlyAllowed, out.OtherChanges)
	for _, g := range out.Groups {
		phase := ""
		if g.Phase == "response" {
			phase = " (answer)"
		}
		fmt.Fprintf(e.Stdout, "  %6d  %s  %s%s  %s -> %s\n", g.Calls, printable(g.Agent), printable(g.Tool), phase, outcomeWord(g.OldDecision), outcomeWord(g.NewDecision))
	}
	return nil
}
