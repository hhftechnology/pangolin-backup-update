package backup

import (
	"bytes"
	"crypto/ecdh"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const GerbilRescueImage = "docker.io/fosrl/gerbil:1.6.1@sha256:03f61662b13d711e2c5f54238deaafe898a718d72dcec38cf0041ad4b932d9d2"
const rescueRelayKey = "gerbil.key"
const wireGuardKeyLength = 32

type RescueRelay struct {
	Hostname  string
	PublicKey string
}

func decodeWireGuardKey(value string) ([]byte, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || len(raw) != wireGuardKeyLength || base64.StdEncoding.EncodeToString(raw) != value ||
		bytes.Equal(raw, make([]byte, wireGuardKeyLength)) {
		return nil, errors.New("expected a canonical nonzero WireGuard key")
	}
	return raw, nil
}

func readVerifiedRelayKey(root string, manifest Manifest, relay RescueRelay) ([]byte, error) {
	for _, entry := range manifest.Entries {
		if entry.Path != rescueRelayKey {
			continue
		}
		if entry.Directory || entry.Size < 44 || entry.Size > 46 {
			break
		}
		body, err := os.ReadFile(filepath.Join(root, rescueRelayKey))
		if err != nil || int64(len(body)) != entry.Size {
			return nil, errors.New("could not read the checked archived Gerbil key")
		}
		return checkRelayIdentity(body, relay.PublicKey)
	}
	return nil, errors.New("relay rehearsal requires an archived gerbil.key")
}

func checkRelayIdentity(private []byte, expectedPublic string) ([]byte, error) {
	keyText := strings.TrimSuffix(strings.TrimSuffix(string(private), "\n"), "\r")
	raw, err := decodeWireGuardKey(keyText)
	if err != nil {
		return nil, errors.New("the archived Gerbil key is not valid")
	}
	key, err := ecdh.X25519().NewPrivateKey(raw)
	if err != nil || base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()) != expectedPublic {
		return nil, errors.New("the archived Gerbil key does not match the independent relay public key")
	}
	return []byte(keyText + "\n"), nil
}

func gerbilRescueService(relay RescueRelay) map[string]any {
	return map[string]any{
		"image": GerbilRescueImage, "pull_policy": "never", "user": "0:0",
		"logging":  map[string]string{"driver": "none"},
		"cap_drop": []string{"ALL"}, "cap_add": []string{"NET_ADMIN"},
		"security_opt": []string{"no-new-privileges:true"},
		"tmpfs":        []string{"/run:rw,noexec,nosuid,nodev,mode=0700,size=1m"},
		"networks":     map[string]any{"rehearsal": map[string]any{"aliases": []string{"gerbil", relay.Hostname}}},
		"depends_on":   map[string]any{"pangolin": map[string]string{"condition": "service_healthy"}},
		"entrypoint":   []string{"/bin/sh", "-ec"},
		"command": []string{`for attempt in $$(seq 1 30); do
  [ ! -s /run/pabu-gerbil.key ] || break
  sleep 1
done
[ -s /run/pabu-gerbil.key ]
exec gerbil --reachableAt=http://gerbil:3004 --generateAndSaveKeyTo=/run/pabu-gerbil.key --remoteConfig=http://pangolin:3001/api/v1/`},
	}
}
