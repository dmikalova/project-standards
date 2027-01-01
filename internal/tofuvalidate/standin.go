package tofuvalidate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Dummy values. A provider checks the format of some values, so dummyText also
// passes as an AWS account ID, which has 12 digits.
const (
	dummyText   = "000000000000"
	dummyBase64 = "c3RhbmQtaW4="                             // "stand-in"
	dummyToken  = "0000000000000000000000000000000000000000" // Cloudflare needs 40 to 80 characters.
)

// standIn returns the SOPS file data with a dummy in place of each encrypted
// value and without the SOPS metadata. SOPS does not encrypt the keys, so this
// needs no access to the secrets.
func standIn(data []byte) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if _, ok := doc["sops"]; !ok {
		return nil, errors.New("not a SOPS file: it has no sops metadata")
	}
	delete(doc, "sops")
	return json.Marshal(dummies("", doc))
}

// dummies replaces the encrypted values in v, which is the value of key.
func dummies(key string, v any) any {
	switch v := v.(type) {
	case map[string]any:
		for k, item := range v {
			v[k] = dummies(k, item)
		}
	case []any:
		for i, item := range v {
			v[i] = dummies(key, item)
		}
	case string:
		if strings.HasPrefix(v, "ENC[") {
			return dummy(key, v)
		}
	}
	return v
}

// dummy returns a value of the type that the encrypted value names. By
// convention, a key that ends in _base64 holds base64, and one that ends in
// _token holds an API token.
func dummy(key, encrypted string) any {
	switch {
	case strings.HasSuffix(encrypted, ",type:int]"), strings.HasSuffix(encrypted, ",type:float]"):
		return 0
	case strings.HasSuffix(encrypted, ",type:bool]"):
		return false
	case (len(key) >= len("_base64") && strings.EqualFold(key[len(key)-len("_base64"):], "_base64")):
		return dummyBase64
	case (len(key) >= len("_token") && strings.EqualFold(key[len(key)-len("_token"):], "_token")):
		return dummyToken
	}
	return dummyText
}

// encrypt encrypts the stand-ins in place to recipient. An empty SOPS config
// replaces the one of the project, which names the real key.
func encrypt(
	work, mirror string,
	secrets []string,
	recipient string,
	env []string,
	run Runner,
) error {
	config := filepath.Join(work, "sops.yaml")
	if err := os.WriteFile(config, []byte("{}\n"), 0o600); err != nil {
		return err
	}
	for _, path := range secrets {
		_, err := run(Command{
			Dir:  mirror,
			Env:  env,
			Name: "sops",
			Args: []string{"--config", config, "encrypt", "--age", recipient, "--in-place", path},
		})
		if err != nil {
			return fmt.Errorf("sops encrypt %s: %w", filepath.Base(path), err)
		}
	}
	return nil
}
