package hostops

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeDocker answers the Compose and inspect calls the start scripts make
// from files in dir, and logs every other call.
const fakeDocker = `#!/bin/sh
cd "$FAKE"
case "$*" in
"compose ps -aq") if [ -f started ] && [ -f ids.after ]; then cat ids.after; else cat ids; fi;;
"compose config --services") if [ -f delay.config ]; then sleep "$(cat delay.config)" </dev/null >/dev/null 2>&1; fi; cat services;;
"compose start --help") cat help-start;;
"compose up --help") cat help-up;;
"compose start"*|"compose up"*) echo "$*" >> calls; : > started;;
inspect*) n=$(cat n 2>/dev/null || echo 0); n=$((n+1)); echo "$n" > n
  if [ -f "delay.$n" ]; then sleep "$(cat "delay.$n")" </dev/null >/dev/null 2>&1; fi
  if [ -f "inspect.$n.json" ]; then cat "inspect.$n.json"; else cat inspect.json; fi;;
*) echo "unexpected: $*" >> calls; exit 1;;
esac
`

type fakeContainer struct {
	Service, Status, Health string
	Restarting              bool
}

func inspectJSON(t *testing.T, cs ...fakeContainer) string {
	t.Helper()
	var out []map[string]any
	for _, c := range cs {
		state := map[string]any{"Status": c.Status, "Restarting": c.Restarting}
		if c.Health != "" {
			state["Health"] = map[string]any{"Status": c.Health}
		}
		out = append(out, map[string]any{
			"Config": map[string]any{"Labels": map[string]string{"com.docker.compose.service": c.Service}},
			"State":  state,
		})
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type readyCase struct {
	script    string
	native    bool
	ids       string
	idsAfter  string
	services  string
	inspects  []string // per poll; the last repeats
	slow      string   // seconds the first poll's inspect takes
	slowList  string   // seconds the service list takes
	maxRun    time.Duration
	wantOK    bool
	wantCalls string
	wantErr   string
}

func runReady(t *testing.T, c readyCase) (string, string, error) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	help := "Usage: docker compose start [SERVICE...]\n"
	upHelp := "Usage: docker compose up [SERVICE...]\n  --wait\n"
	if c.native {
		help += "      --wait-timeout int\n"
		upHelp += "      --wait-timeout int\n"
	}
	files := map[string]string{
		"bin/docker": fakeDocker, "ids": c.ids, "services": c.services,
		"help-start": help, "help-up": upHelp,
	}
	if c.idsAfter != "" {
		files["ids.after"] = c.idsAfter
	}
	if c.slow != "" {
		files["delay.1"] = c.slow
	}
	if c.slowList != "" {
		files["delay.config"] = c.slowList
	}
	for i, body := range c.inspects {
		files["inspect."+strconv.Itoa(i+1)+".json"] = body
		files["inspect.json"] = body
	}
	for name, body := range files {
		mode := os.FileMode(0o600)
		if name == "bin/docker" {
			mode = 0o700
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.Replace(c.script, `cd "$S"`, `cd "$FAKE"`, 1)
	script = strings.ReplaceAll(script, "python3 -I - 180 ", "python3 -I - 3 ")
	cmd := exec.Command(bash, "-euo", "pipefail", "-c", script)
	cmd.Env = append(os.Environ(), "FAKE="+dir, "PATH="+bin+":"+os.Getenv("PATH"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	start := time.Now()
	err = cmd.Run()
	limit := 20 * time.Second
	if c.maxRun > 0 {
		limit = c.maxRun
	}
	if time.Since(start) > limit {
		t.Fatalf("readiness check ran %v, limit %v", time.Since(start), limit)
	}
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	return strings.TrimSpace(string(calls)), stderr.String(), err
}

// F11: Compose without start --wait (Ubuntu and Debian's own 2.40 package)
// restarts the same containers and waits with a bounded readiness check.
func TestStartScriptsWaitForTheSameContainers(t *testing.T) {
	running := func(service string) fakeContainer { return fakeContainer{Service: service, Status: "running"} }
	healthy := func(service, health string) fakeContainer {
		return fakeContainer{Service: service, Status: "running", Health: health}
	}
	services := "pangolin\ngerbil\ntraefik\n"
	ids := "aaa\nbbb\nccc\n"
	cases := map[string]readyCase{
		"delayed healthy": {script: RestartSource, ids: ids, services: services, inspects: []string{
			inspectJSON(t, healthy("pangolin", "starting"), running("gerbil"), running("traefik")),
			inspectJSON(t, healthy("pangolin", "healthy"), running("gerbil"), running("traefik")),
		}, wantOK: true, wantCalls: "compose start"},
		"no health check is running only": {script: RestartSource, ids: ids, services: services, inspects: []string{
			inspectJSON(t, running("pangolin"), running("gerbil"), running("traefik")),
		}, wantOK: true, wantCalls: "compose start"},
		"unhealthy refused": {script: RestartSource, ids: ids, services: services, inspects: []string{
			inspectJSON(t, healthy("pangolin", "unhealthy"), running("gerbil"), running("traefik")),
		}, wantErr: "pangolin is unhealthy"},
		"starting times out": {script: RestartSource, ids: ids, services: services, inspects: []string{
			inspectJSON(t, healthy("pangolin", "starting"), running("gerbil"), running("traefik")),
		}, wantErr: "timed out"},
		"exited refused": {script: RestartSource, ids: ids, services: services, inspects: []string{
			inspectJSON(t, running("pangolin"), fakeContainer{Service: "gerbil", Status: "exited"}, running("traefik")),
		}, wantErr: "gerbil is exited"},
		"restarting refused": {script: RestartSource, ids: ids, services: services, inspects: []string{
			inspectJSON(t, running("pangolin"), fakeContainer{Service: "gerbil", Status: "running", Restarting: true}, running("traefik")),
		}, wantErr: "gerbil is running"},
		"recreated containers refused": {script: RestartSource, ids: ids, idsAfter: "aaa\nbbb\nddd\n", services: services, inspects: []string{
			inspectJSON(t, running("pangolin"), running("gerbil"), running("traefik")),
		}, wantErr: "containers changed"},
		"unexpected service refused": {script: RestartSource, ids: ids, services: services, inspects: []string{
			inspectJSON(t, running("pangolin"), running("gerbil"), running("intruder")),
		}, wantErr: "unexpected service"},
		"missing service refused": {script: RestartSource, ids: "aaa\nbbb\n", services: services, inspects: []string{
			inspectJSON(t, running("pangolin"), running("gerbil")),
		}, wantErr: "a service has no container"},
		"native wait kept": {script: RestartSource, native: true, ids: ids, services: services, inspects: []string{
			inspectJSON(t, healthy("pangolin", "healthy"), running("gerbil"), running("traefik")),
		}, wantOK: true, wantCalls: "compose start --wait --wait-timeout 180"},
		"cold destination without wait": {script: StartDestination, ids: "", idsAfter: ids, services: services, inspects: []string{
			inspectJSON(t, fakeContainer{Service: "pangolin", Status: "created"}, running("gerbil"), running("traefik")),
			inspectJSON(t, healthy("pangolin", "healthy"), running("gerbil"), running("traefik")),
		}, wantOK: true, wantCalls: "compose up -d"},
		"cold destination native": {script: StartDestination, native: true, ids: ids, services: services, inspects: []string{
			inspectJSON(t, running("pangolin"), running("gerbil"), running("traefik")),
		}, wantOK: true, wantCalls: "compose up -d --wait --wait-timeout 180"},
		// The readiness limit (3 seconds here) holds even when a single
		// Docker call would end after it with the stack ready: the check
		// ends well before the 10-second call would, with room for a busy
		// test machine.
		"slow poll past the deadline": {script: RestartSource, ids: ids, services: services, slow: "10", maxRun: 7 * time.Second, inspects: []string{
			inspectJSON(t, running("pangolin"), running("gerbil"), running("traefik")),
		}, wantErr: "timed out"},
		// The service list is read inside the same limit, so a slow
		// docker compose config cannot stretch it.
		"slow service list past the deadline": {script: RestartSource, ids: ids, services: services, slowList: "10", maxRun: 7 * time.Second, inspects: []string{
			inspectJSON(t, running("pangolin"), running("gerbil"), running("traefik")),
		}, wantErr: "timed out"},
		"cold destination unhealthy": {script: StartDestination, ids: "", idsAfter: ids, services: services, inspects: []string{
			inspectJSON(t, healthy("pangolin", "unhealthy"), running("gerbil"), running("traefik")),
		}, wantErr: "pangolin is unhealthy"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			calls, stderr, err := runReady(t, c)
			if c.wantOK && err != nil {
				t.Fatalf("failed: %v %s", err, stderr)
			}
			if !c.wantOK && (err == nil || !strings.Contains(stderr, c.wantErr)) {
				t.Fatalf("got %v %q, want failure %q", err, stderr, c.wantErr)
			}
			if c.wantCalls != "" && calls != c.wantCalls {
				t.Fatalf("calls %q, want %q", calls, c.wantCalls)
			}
			if strings.Contains(calls, "unexpected") || (c.script == RestartSource && strings.Contains(calls, "compose up")) {
				t.Fatalf("restart ran %q", calls)
			}
		})
	}
	// A stopped source with no containers is never started.
	if _, _, err := runReady(t, readyCase{script: RestartSource, ids: "", services: services}); err == nil {
		t.Fatal("restart ran with no recorded containers")
	}
}
