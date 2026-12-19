package backup

import "regexp"

const NewtRescueImage = "docker.io/fosrl/newt:1.22.2@sha256:811c1b8c383f344b60e9a264bcc4b087496de9b4a56637e7fc78e3b43c587f34"
const RescueMarkerAddress = "172.30.238.4"
const RescueMarkerPath = "/pabu-rescue-marker"
const RescueMarkerPort = "18080"
const RescueTunnelPort = "18081"
const rescueMarkerSubnet = "172.30.238.0/28"

var rescueMarkerPattern = regexp.MustCompile(`^[a-z2-7]{26}$`)

func addNewtFixture(services, networks map[string]any, uid, origin, marker string) {
	container := func(image string) map[string]any {
		return map[string]any{
			"image": image, "pull_policy": "never", "user": uid,
			"logging":  map[string]string{"driver": "none"},
			"cap_drop": []string{"ALL"}, "security_opt": []string{"no-new-privileges:true"},
		}
	}
	networks["marker"] = map[string]any{
		"internal": true,
		"ipam":     map[string]any{"config": []map[string]string{{"subnet": rescueMarkerSubnet}}},
	}
	witness := container(PangolinRescueImage)
	witness["networks"] = map[string]any{"marker": map[string]string{"ipv4_address": RescueMarkerAddress}}
	witness["environment"] = map[string]string{"PABU_MARKER": marker}
	witness["entrypoint"] = []string{"node", "-e"}
	witness["command"] = []string{`require("http").createServer((req,res)=>{
  if(req.method==="GET" && req.url==="` + RescueMarkerPath + `"){ res.end(process.env.PABU_MARKER); return; }
  res.statusCode=404; res.end();
}).listen(` + RescueMarkerPort + `,"0.0.0.0")`}
	services["origin-proof"] = witness

	newt := container(NewtRescueImage)
	newt["networks"] = []string{"rehearsal", "marker"}
	newt["tmpfs"] = []string{"/tmp:rw,noexec,nosuid,nodev,mode=1777,size=16m"}
	newt["environment"] = map[string]string{
		"PANGOLIN_ENDPOINT": origin, "SSL_CERT_FILE": "/tmp/pabu-ca.pem", "HOME": "/tmp",
	}
	newt["entrypoint"] = []string{"/bin/sh", "-ec"}
	newt["command"] = []string{`for attempt in $$(seq 1 60); do
  [ ! -s /tmp/pabu-newt.ready ] || break
  sleep 1
done
[ -s /tmp/pabu-newt.ready ]
{ IFS= read -r NEWT_ID; IFS= read -r NEWT_SECRET; } < /tmp/pabu-newt.ready
export NEWT_ID NEWT_SECRET
exec newt`}
	services["newt"] = newt

	edge := container(TraefikRescueImage)
	edge["network_mode"] = "service:gerbil"
	edge["depends_on"] = []string{"gerbil"}
	edge["command"] = []string{
		"--entrypoints.tcp-" + RescueTunnelPort + ".address=:" + RescueTunnelPort,
		"--providers.http.endpoint=http://pangolin:3001/api/v1/traefik-config",
		"--providers.http.pollinterval=2s",
	}
	services["tunnel-edge"] = edge
}
