package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
)

// Agent identity in Lite mode: the caller names the agent and its groups, and signs the claim with a shared
// secret. SPEC section 8 calls this "SDK key plus signed agent id in dev". OIDC workload identity replaces it
// in Azure. TODO(phase-2).
const (
	HeaderAgent     = "X-Tollgate-Agent"
	HeaderGroups    = "X-Tollgate-Groups"
	HeaderSignature = "X-Tollgate-Signature"
)

// Identity is who is calling.
type Identity struct {
	AgentID string
	Groups  []string
}

// Sign makes the signature an agent must send. Groups are signed too, so an agent cannot claim a group it does not have.
func Sign(secret, agentID string, groups []string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte("tollgate-agent-v1\n" + agentID + "\n" + strings.Join(groups, ",")))
	return hex.EncodeToString(m.Sum(nil))
}

// SignRequest adds the identity headers to a request an agent is about to send.
func SignRequest(r *http.Request, secret, agentID string, groups []string) {
	r.Header.Set(HeaderAgent, agentID)
	r.Header.Set(HeaderGroups, strings.Join(groups, ","))
	r.Header.Set(HeaderSignature, Sign(secret, agentID, groups))
}

var errIdentity = errors.New("missing or invalid agent identity")

// identify checks the identity headers.
func identify(r *http.Request, secret string) (Identity, error) {
	id := r.Header.Get(HeaderAgent)
	if id == "" || len(id) > 200 || secret == "" {
		return Identity{}, errIdentity
	}
	var groups []string
	if g := r.Header.Get(HeaderGroups); g != "" {
		groups = strings.Split(g, ",")
	}
	want, err := hex.DecodeString(Sign(secret, id, groups))
	got, derr := hex.DecodeString(r.Header.Get(HeaderSignature))
	if err != nil || derr != nil || !hmac.Equal(want, got) {
		return Identity{}, errIdentity
	}
	return Identity{AgentID: id, Groups: groups}, nil
}
