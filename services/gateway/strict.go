package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// The gateway and the tool server must read a message the same way. Go's JSON decoder matches field names
// without regard to case and keeps the last of two equal keys. Most tool servers do neither. A message such as
//
//	{"method":"tools/call","METHOD":"ping", ...}
//
// would be a harmless "ping" to the gateway and a real tools/call to the tool server. So the gateway refuses any
// message that two parsers could read differently: an object with a repeated key, an object with keys that
// differ only by case, or a key that is a known field written in the wrong case. Whatever it checks is also
// what it forwards: a tools/call is re-encoded from the checked data and the original bytes are never sent.

// knownFields are the JSON-RPC and MCP names whose exact spelling matters.
var knownFields = map[string]bool{
	"jsonrpc": true, "id": true, "method": true, "params": true, "result": true, "error": true,
	"name": true, "arguments": true,
}

var errAmbiguous = errors.New("the message is ambiguous: a key is repeated, or two keys differ only by case")

// checkStrict walks all of a JSON document and refuses anything a second parser could read differently.
func checkStrict(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := walk(dec, 0); err != nil {
		return err
	}
	// Anything after the first value is something else a parser might read.
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("the message has extra data after the JSON value")
	}
	return nil
}

func walk(dec *json.Decoder, depth int) error {
	if depth > 64 {
		return errors.New("the message is nested too deeply")
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch d {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return err
			}
			key, _ := kt.(string)
			lower := strings.ToLower(key)
			if seen[lower] {
				return errAmbiguous
			}
			seen[lower] = true
			if knownFields[lower] && key != lower {
				return fmt.Errorf("the key %q must be written %q", key, lower)
			}
			if err := walk(dec, depth+1); err != nil {
				return err
			}
		}
		_, err = dec.Token() // the closing brace
		return err
	case '[':
		for dec.More() {
			if err := walk(dec, depth+1); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	return nil
}

// exactFields splits an object into its fields, matching names exactly. It must only be used after checkStrict.
func exactFields(raw []byte) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSpace(raw), &m); err != nil {
		return nil, err
	}
	return m, nil
}

func stringField(m map[string]json.RawMessage, k string) (string, bool) {
	v, ok := m[k]
	if !ok {
		return "", false
	}
	var s string
	if json.Unmarshal(v, &s) != nil {
		return "", false
	}
	return s, true
}
