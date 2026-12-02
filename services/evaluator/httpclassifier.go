package evaluator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// MaxClassifierText is how much text is sent to the classifier. Longer text is cut, because the model only needs
// the start of each part and a huge request would make the check slow.
const MaxClassifierText = 20000

// HTTPClassifier calls the classifier service (services/classifier, python -m tollgate_classifier.serve).
// It has a short timeout. A slow or broken service is an error, and the rule's failure mode decides what happens.
type HTTPClassifier struct {
	URL     string // base address, for example http://classifier:8090
	Token   string // optional bearer token
	Timeout time.Duration
	Client  *http.Client
}

// NewHTTPClassifier returns a client with a 250 ms timeout.
func NewHTTPClassifier(url, token string) *HTTPClassifier {
	return &HTTPClassifier{URL: strings.TrimRight(url, "/"), Token: token, Timeout: 250 * time.Millisecond, Client: &http.Client{}}
}

type scoreReq struct {
	Model string `json:"model"`
	Text  string `json:"text"`
}

type scoreResp struct {
	Score float64 `json:"score"`
}

// Score asks the service for a score between 0 and 1.
func (h *HTTPClassifier) Score(model, text string) (float64, error) {
	if len(text) > MaxClassifierText {
		text = text[:MaxClassifierText]
	}
	body, _ := json.Marshal(scoreReq{Model: model, Text: text})
	ctx, cancel := context.WithTimeout(context.Background(), h.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.URL+"/v1/score", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if h.Token != "" {
		req.Header.Set("Authorization", "Bearer "+h.Token)
	}
	resp, err := h.Client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("classifier: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return 0, fmt.Errorf("classifier: status %d", resp.StatusCode)
	}
	var out scoreResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out); err != nil {
		return 0, fmt.Errorf("classifier: bad answer: %w", err)
	}
	if out.Score < 0 || out.Score > 1 || out.Score != out.Score {
		return 0, fmt.Errorf("classifier: score %v out of range", out.Score)
	}
	return out.Score, nil
}
