package backup

import (
	"fmt"
	"path/filepath"
)

const RescueGuardDeniedIP = "172.29.237.4"
const RescueGuardUnlistedIP = "172.29.237.5"
const rescueGuardControlIP = "172.29.237.6"
const CrowdSecBouncerModule = "github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin"
const rescueGuardSubnet = "172.29.237.0/28"

func stageGuardConfig(project, hostname string) error {
	rule := fmt.Sprintf("Host(\x60%s\x60) && Path(\x60%s\x60)", hostname, RescueMarkerPath)
	body := fmt.Sprintf(`http:
  routers:
    guard:
      rule: %q
      entryPoints: [guard]
      tls: {}
      service: tunnel
      middlewares: [crowdsec]
  services:
    tunnel:
      loadBalancer:
        servers: [{url: "http://gerbil:%s"}]
  middlewares:
    crowdsec:
      plugin:
        pabu:
          enabled: true
          crowdsecMode: stream
          crowdsecLapiHost: "crowdsec:8080"
          crowdsecLapiKeyFile: /tmp/pabu-bouncer-key
          streamStartupBlock: true
          httpTimeoutSeconds: 1
          updateIntervalSeconds: 2
          updateMaxFailure: 3
tls:
  certificates:
    - certFile: /fixture-tls/server.pem
      keyFile: /fixture-tls/server.key
`, rule, RescueTunnelPort)
	return writeRescueFile(filepath.Join(project, "guard.yml"), []byte(body))
}

func addGuardFixture(services, networks map[string]any, uid string) {
	networks["probe-clients"] = map[string]any{
		"internal": true,
		"ipam":     map[string]any{"config": []map[string]string{{"subnet": rescueGuardSubnet}}},
	}
	client := func(ip string) map[string]any {
		return map[string]any{
			"image": PangolinRescueImage, "pull_policy": "never", "user": uid,
			"cap_drop": []string{"ALL"}, "security_opt": []string{"no-new-privileges:true"},
			"logging":    map[string]string{"driver": "none"},
			"entrypoint": []string{"/bin/sleep"}, "command": []string{"infinity"},
			"networks": map[string]any{"probe-clients": map[string]string{"ipv4_address": ip}},
		}
	}
	services["guard-denied"] = client(RescueGuardDeniedIP)
	services["guard-unlisted"] = client(RescueGuardUnlistedIP)
	services["guard-control"] = client(rescueGuardControlIP)
	services["guard"] = map[string]any{
		"image": TraefikRescueImage, "pull_policy": "never", "user": uid,
		"cap_drop": []string{"ALL"}, "security_opt": []string{"no-new-privileges:true"},
		"logging": map[string]string{"driver": "none"}, "working_dir": "/tmp",
		"networks": []string{"probe-clients", "rehearsal"},
		"volumes": []string{
			"./guard.yml:/guard.yml:ro", "./edge/tls:/fixture-tls:ro",
			"./guard-plugin:/tmp/plugins-local/src/" + CrowdSecBouncerModule + ":ro",
		},
		"entrypoint": []string{"/bin/sh", "-ec"},
		"command": []string{`for attempt in $$(seq 1 60); do
  [ ! -s /tmp/pabu-bouncer-key ] || break
  sleep 1
done
[ -s /tmp/pabu-bouncer-key ]
exec traefik --entrypoints.guard.address=:8443 --providers.file.filename=/guard.yml --experimental.localplugins.pabu.modulename=` + CrowdSecBouncerModule},
	}
}
