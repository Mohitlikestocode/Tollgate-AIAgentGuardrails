package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Agent identity in Lite mode: the caller names the agent and its groups and signs the claim, with a timestamp,
// using a secret shared with the gateway. SPEC section 8 calls this "SDK key plus signed agent id in dev".
//
// What this does and does not give you:
//   - A caller cannot change the agent id or the groups of a signed request, and cannot reuse one after
//     MaxClockSkew.
//   - Every agent that holds the shared secret can sign for ANY agent id and ANY groups. Treat the secret as the
//     power to be any agent. Per-agent keys or OIDC workload identity replace this. TODO(phase-2).
//   - A captured request can be replayed inside the time window.
const (
	HeaderAgent     = "X-Tollgate-Agent"
	HeaderGroups    = "X-Tollgate-Groups"
	HeaderTimestamp = "X-Tollgate-Timestamp"
	HeaderSignature = "X-Tollgate-Signature"

	// MaxClockSkew is how far a request's timestamp may be from the gateway's clock.
	MaxClockSkew = 60 * time.Second
)

// Identity is who is calling.
type Identity struct {
	AgentID string
	Groups  []string
}

// canonical writes the signed text. Each part has its length in front of it, so no choice of ids or groups can
// make two different identities produce the same text.
func canonical(agentID string, groups []string, ts int64) string {
	var b strings.Builder
	b.WriteString("tollgate-agent-v2\n")
	b.WriteString(strconv.FormatInt(ts, 10))
	b.WriteString("\n")
	b.WriteString(strconv.Itoa(len(agentID)) + ":" + agentID + "\n")
	b.WriteString(strconv.Itoa(len(groups)) + "\n")
	for _, g := range groups {
		b.WriteString(strconv.Itoa(len(g)) + ":" + g + "\n")
	}
	return b.String()
}

// Sign makes the signature an agent must send.
func Sign(secret, agentID string, groups []string, ts int64) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(canonical(agentID, groups, ts)))
	return hex.EncodeToString(m.Sum(nil))
}

// SignRequest adds the identity headers to a request an agent is about to send.
func SignRequest(r *http.Request, secret, agentID string, groups []string) {
	ts := time.Now().Unix()
	r.Header.Set(HeaderAgent, agentID)
	r.Header.Set(HeaderGroups, strings.Join(groups, ","))
	r.Header.Set(HeaderTimestamp, strconv.FormatInt(ts, 10))
	r.Header.Set(HeaderSignature, Sign(secret, agentID, groups, ts))
}

var errIdentity = errors.New("missing or invalid agent identity")

// cleanName accepts a name that is printable, not too long, and free of the characters the header format uses.
func cleanName(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == ',' {
			return false
		}
	}
	return true
}

// identify checks the identity headers against the clock.
func identify(r *http.Request, secret string, now time.Time) (Identity, error) {
	id := r.Header.Get(HeaderAgent)
	if secret == "" || !cleanName(id, 200) {
		return Identity{}, errIdentity
	}
	var groups []string
	if g := r.Header.Get(HeaderGroups); g != "" {
		groups = strings.Split(g, ",")
		for _, name := range groups {
			if !cleanName(name, 100) {
				return Identity{}, errIdentity
			}
		}
	}
	ts, err := strconv.ParseInt(r.Header.Get(HeaderTimestamp), 10, 64)
	if err != nil {
		return Identity{}, errIdentity
	}
	if skew := now.Sub(time.Unix(ts, 0)); skew > MaxClockSkew || skew < -MaxClockSkew {
		return Identity{}, errIdentity
	}
	want, err := hex.DecodeString(Sign(secret, id, groups, ts))
	got, derr := hex.DecodeString(r.Header.Get(HeaderSignature))
	if err != nil || derr != nil || !hmac.Equal(want, got) {
		return Identity{}, errIdentity
	}
	return Identity{AgentID: id, Groups: groups}, nil
}
