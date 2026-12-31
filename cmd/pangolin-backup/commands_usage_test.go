package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filippo.io/age"
)

// Every command refuses incomplete or unsafe arguments before touching a
// file, Docker or the network.
func TestCommandsRefuseIncompleteArguments(t *testing.T) {
	dir := t.TempDir()
	notPEM := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0600); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		args []string
		want string
	}{
		"no command":              {nil, "expected archive"},
		"unknown command":         {[]string{"launch"}, "expected archive"},
		"stage sqlite":            {[]string{"stage-pangolin-sqlite"}, "use stage-pangolin-sqlite"},
		"stage sqlite extra":      {[]string{"stage-pangolin-sqlite", "--compose-dir", "/a", "--new-stage", "/b", "x"}, "use stage-pangolin-sqlite"},
		"staged https flag":       {[]string{"verify-staged-https", "--unknown"}, "use verify-staged-https"},
		"staged https address":    {[]string{"verify-staged-https", "--address", "host:443"}, "literal IPv4"},
		"staged https ca":         {[]string{"verify-staged-https", "--address", "192.0.2.1:443", "--ca-file", notPEM}, "no usable certificate"},
		"staged https ca missing": {[]string{"verify-staged-https", "--address", "192.0.2.1:443", "--ca-file", filepath.Join(dir, "none")}, "trusted lab CA"},
		"probe flag":              {[]string{"probe-staged-pangolin", "extra"}, "use probe-staged-pangolin"},
		"probe address":           {[]string{"probe-staged-pangolin", "--address", "nope"}, "literal IPv4"},
		"probe ca":                {[]string{"probe-staged-pangolin", "--address", "192.0.2.1:443", "--ca-file", notPEM}, "no usable certificate"},
		"boot rescue":             {[]string{"boot-rescue"}, "use boot-rescue"},
		"boot rescue version":     {[]string{"boot-rescue", "--isolated-local-docker", "--source-version", "1.0.0", "--archive", "a", "--identity-file", "b", "--expected-sha256", "c", "--account-sha256", "d"}, "use boot-rescue"},
		"boot rescue identity": {[]string{"boot-rescue", "--isolated-local-docker", "--source-version", "1.28.3", "--archive", "a",
			"--identity-file", filepath.Join(dir, "none"), "--expected-sha256", "c", "--account-sha256", "d"}, "regular file"},
		"archive none":           {[]string{"archive"}, "expected archive create"},
		"archive unknown":        {[]string{"archive", "unpack"}, "expected archive create"},
		"archive create":         {[]string{"archive", "create", "--staged", dir}, "use archive create"},
		"archive create key":     {[]string{"archive", "create", "--staged", dir, "--recipient-file", filepath.Join(dir, "none"), "--output", filepath.Join(dir, "out.age")}, "regular file"},
		"archive verify":         {[]string{"archive", "verify", "--archive", "a"}, "use archive verify"},
		"archive restore":        {[]string{"archive", "restore", "--archive", "a", "--identity-file", "b"}, "use archive verify"},
		"rescue both modes":      {[]string{"archive", "prepare-rescue", "--archive", "a", "--identity-file", "b", "--destination", "c", "--json", "--dry-run"}, "not both"},
		"rescue without digest":  {[]string{"archive", "prepare-rescue", "--archive", "a", "--identity-file", "b", "--destination", "c"}, "must not be empty"},
		"verify empty digest":    {[]string{"archive", "verify", "--archive", "a", "--identity-file", "b", "--expected-sha256", ""}, "must not be empty"},
		"route parity":           {[]string{"verify-route-parity"}, ""},
		"discover updates":       {[]string{"discover-updates", "--bad"}, ""},
		"plan update":            {[]string{"plan-update", "--bad"}, ""},
		"recheck update":         {[]string{"recheck-update", "--bad"}, ""},
		"rehearse sqlite":        {[]string{"rehearse-sqlite-update", "--bad"}, ""},
		"serve enrolled rescue":  {[]string{"serve-enrolled-rescue", "--bad"}, ""},
		"stage enrolled rescue":  {[]string{"stage-enrolled-rescue", "--bad"}, ""},
		"verify enrolled rescue": {[]string{"verify-enrolled-rescue", "--bad"}, ""},
		"prepare https rescue":   {[]string{"prepare-https-rescue", "--bad"}, ""},
		"rehearse https rescue":  {[]string{"rehearse-https-rescue", "--bad"}, ""},
		"service inventory":      {[]string{"service-inventory", "--bad"}, ""},
		"host preflight":         {[]string{"host-preflight", "--bad"}, ""},
		"check host":             {[]string{"check-host", "--bad"}, "use check-host"},
		"check upstream":         {[]string{"check-upstream", "--bad"}, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			err := command(context.Background(), c.args, &out)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error containing %q", err, c.want)
			}
			if out.Len() != 0 {
				t.Fatalf("refused command printed %q", out.String())
			}
		})
	}
}

func TestReadAgeKeyFile(t *testing.T) {
	dir := t.TempDir()
	key, err := age.GenerateHybridIdentity()
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, body string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	good := write("good", "# created today\n\n"+key.String()+"\n", 0600)
	if got, err := readAgeKey(good, true); err != nil || got != key.String() {
		t.Fatalf("read %q %v", got, err)
	}
	if _, err := readAgeKey(write("two", key.String()+"\n"+key.String()+"\n", 0600), true); err == nil || !strings.Contains(err.Error(), "exactly one") {
		t.Fatalf("two keys: %v", err)
	}
	if _, err := readAgeKey(write("empty", "# nothing\n", 0600), true); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("empty: %v", err)
	}
	if _, err := readAgeKey(write("shared", key.String(), 0644), true); err == nil {
		t.Fatal("a shared private key file was accepted")
	}
	if _, err := readAgeKey(write("big", strings.Repeat("x", 5000), 0600), true); err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("large file: %v", err)
	}
	if _, err := readAgeKey(dir, false); err == nil {
		t.Fatal("a directory was accepted")
	}
}

func TestPlanUpdateCommand(t *testing.T) {
	dir := t.TempDir()
	hash := func(ch string) string { return "sha256:" + strings.Repeat(ch, 64) }
	write := func(name, body string, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	inventory := write("inventory.json", `{"services":[{"container":"pg-web","state":"running","configuredImage":"fosrl/pangolin:1.28.3@`+hash("a")+`","imageId":"`+hash("c")+`"}]}`, 0600)
	targets := write("targets.json", `{"targets":[{"container":"pg-web","expectedImageId":"`+hash("c")+`","targetImage":"docker.io/fosrl/pangolin:1.28.4@`+hash("b")+`"}]}`, 0600)
	var out bytes.Buffer
	if err := command(context.Background(), []string{"plan-update", "--inventory", inventory, "--targets", targets}, &out); err != nil {
		t.Fatalf("plan-update: %v", err)
	}
	if !strings.Contains(out.String(), `"dryRun":true`) || !strings.Contains(out.String(), "review_required") {
		t.Fatalf("unexpected plan %s", out.String())
	}
	shared := write("shared.json", "{}", 0644)
	for name, args := range map[string][]string{
		"missing targets":  {"plan-update", "--inventory", inventory},
		"shared inventory": {"plan-update", "--inventory", shared, "--targets", targets},
		"shared targets":   {"plan-update", "--inventory", inventory, "--targets", shared},
		"bad targets":      {"plan-update", "--inventory", inventory, "--targets", write("bad.json", "[]", 0600)},
	} {
		if err := command(context.Background(), args, &out); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := command(cancelled, []string{"plan-update", "--inventory", inventory, "--targets", targets}, &out); err == nil {
		t.Fatal("cancelled plan ran")
	}
}

func TestVerifyRouteParityArguments(t *testing.T) {
	dir := t.TempDir()
	roster := filepath.Join(dir, "roster.json")
	if err := os.WriteFile(roster, []byte(`{"routes":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	notPEM := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(notPEM, []byte("nope"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"no roster":     {[]string{"--source", "192.0.2.1:443", "--destination", "192.0.2.2:443"}, "use verify-route-parity"},
		"bad addresses": {[]string{"--source", "a", "--destination", "b", "--roster", roster}, "literal IPv4"},
		"missing file":  {[]string{"--source", "192.0.2.1:443", "--destination", "192.0.2.2:443", "--roster", filepath.Join(dir, "none")}, "regular file"},
		"bad ca":        {[]string{"--source", "192.0.2.1:443", "--destination", "192.0.2.2:443", "--roster", roster, "--ca-file", notPEM}, "no usable certificate"},
		"empty roster":  {[]string{"--source", "192.0.2.1:443", "--destination", "192.0.2.2:443", "--scope-domain", "example.org", "--roster", roster}, ""},
	} {
		var out bytes.Buffer
		if err := verifyRouteParity(context.Background(), c.args, &out); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}
