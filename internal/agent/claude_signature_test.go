// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"bytes"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// A release key of the kinds in use today is accepted, and only with its own
// signature: Anthropic may move to a newer one than today's RSA (#527).
func TestClaudeSignatureKeyKinds(t *testing.T) {
	manifest := []byte(`{"version":"9.9.9"}`)
	for name, config := range map[string]*packet.Config{
		"RSA":     {Algorithm: packet.PubKeyAlgoRSA, RSABits: 2048},
		"EdDSA":   {Algorithm: packet.PubKeyAlgoEdDSA},
		"Ed25519": {Algorithm: packet.PubKeyAlgoEd25519},
	} {
		t.Run(name, func(t *testing.T) {
			key, err := openpgp.NewEntity("test", "", "test@example.com", config)
			if err != nil {
				t.Fatal(err)
			}
			trustKey(t, key)
			var signature bytes.Buffer
			if err := openpgp.ArmoredDetachSign(&signature, key, bytes.NewReader(manifest), config); err != nil {
				t.Fatal(err)
			}
			if err := checkClaudeSignature(manifest, signature.Bytes()); err != nil {
				t.Errorf("a good signature is refused: %v", err)
			}
			if checkClaudeSignature(append(manifest, ' '), signature.Bytes()) == nil {
				t.Error("a changed manifest is accepted")
			}
			other, _ := openpgp.NewEntity("other", "", "other@example.com", config)
			signature.Reset()
			if err := openpgp.ArmoredDetachSign(&signature, other, bytes.NewReader(manifest), config); err != nil {
				t.Fatal(err)
			}
			if checkClaudeSignature(manifest, signature.Bytes()) == nil {
				t.Error("another key's signature is accepted")
			}
		})
	}
}
