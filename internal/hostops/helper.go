//go:build unix

package hostops

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"
)

// helperEnv holds what RunHelper reads from the system, so tests can stand in
// for root ownership and for replacing the process.
type helperEnv struct {
	euid  int
	owner uint32
	// top is the last folder whose ownership is checked, "/" outside tests.
	top        string
	config     string
	executable func() (string, error)
	getenv     func(string) string
	exec       func(path string, argv, env []string) error
}

var defaultEnv = helperEnv{
	euid:       os.Geteuid(),
	owner:      0,
	top:        "/",
	config:     ConfigPath,
	executable: os.Executable,
	getenv:     os.Getenv,
	exec:       syscall.Exec,
}

// searchPath is the only place the helper looks for sh, bash and python3.
var searchPath = []string{"/usr/local/sbin", "/usr/local/bin", "/usr/sbin", "/usr/bin", "/sbin", "/bin"}

type rootConfig struct {
	Stacks []string `json:"stacks"`
}

// RunHelper serves `pabu-host root CHECK|OPERATION STACK [ARGS]`. sudo starts
// it as root. It returns an exit code; on success the operation replaces the
// helper process, so stdin, stdout and the exit status pass straight through.
func RunHelper(args []string, stdout, stderr io.Writer) int {
	return defaultEnv.run(args, stdout, stderr)
}

func (e helperEnv) run(args []string, stdout, stderr io.Writer) int {
	if e.euid != 0 {
		_, _ = fmt.Fprintln(stderr, "pabu-host root must be started by sudo")
		return 2
	}
	if err := e.checkSelf(); err != nil {
		_, _ = fmt.Fprintln(stderr, "pabu-host refused to run:", err)
		return 2
	}
	if len(args) < 2 {
		_, _ = fmt.Fprintln(stderr, "usage: pabu-host root check STACK DIGEST | pabu-host root OPERATION STACK [ARGS]")
		return 2
	}
	name, stack, extra := args[0], args[1], args[2:]
	config, configErr := e.loadConfig()
	if name == "check" {
		// One word answers the controller's prerequisite check.
		switch {
		case configErr != nil:
			_, _ = fmt.Fprintln(stdout, "config")
		case len(extra) != 1 || extra[0] != Digest():
			_, _ = fmt.Fprintln(stdout, "stale")
		case !slices.Contains(config.Stacks, stack):
			_, _ = fmt.Fprintln(stdout, "stack")
		case e.stackOwned(stack) != nil:
			_, _ = fmt.Fprintln(stdout, "owner")
		default:
			_, _ = fmt.Fprintln(stdout, "ok")
		}
		return 0
	}
	if configErr != nil {
		_, _ = fmt.Fprintln(stderr, "pabu-host refused to run:", configErr)
		return 2
	}
	if !slices.Contains(config.Stacks, stack) {
		_, _ = fmt.Fprintln(stderr, "pabu-host refused to run: this Pangolin folder is not listed in", e.config)
		return 2
	}
	if err := e.stackOwned(stack); err != nil {
		_, _ = fmt.Fprintln(stderr, "pabu-host refused to run:", err)
		return 2
	}
	argv, err := Command(name, stack, extra...)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "pabu-host refused to run:", err)
		return 2
	}
	program, err := lookPath(argv[0])
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "pabu-host could not find", argv[0])
		return 127
	}
	env := []string{"PATH=" + strings.Join(searchPath, ":"), "LC_ALL=C", "HOME=/root"}
	for _, key := range []string{"SUDO_USER", "SUDO_UID", "SUDO_GID"} {
		if value := e.getenv(key); value != "" && !strings.ContainsAny(value, "\n\x00") {
			env = append(env, key+"="+value)
		}
	}
	if name == "probe" {
		env = append(env, "PABU_VIA_HELPER=1")
	}
	if err := e.exec(program, argv, env); err != nil {
		_, _ = fmt.Fprintln(stderr, "pabu-host could not start the operation")
		return 126
	}
	return 0
}

func lookPath(name string) (string, error) {
	for _, dir := range searchPath {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return path, nil
		}
	}
	return "", os.ErrNotExist
}

// rootOwned refuses a path, or any folder above it, that someone other than
// root could replace or edit.
func (e helperEnv) rootOwned(path string, regular bool) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if regular && !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	for current := path; ; current = filepath.Dir(current) {
		if current != path {
			if info, err = os.Lstat(current); err != nil {
				return err
			}
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != e.owner || info.Mode().Perm()&0o022 != 0 || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%s must be owned by root and writable only by root", current)
		}
		if current == e.top || current == filepath.Dir(current) {
			return nil
		}
	}
}

// stackOwned refuses a Pangolin folder that the SSH user could swap under
// root. Root reads and writes the folder, and the .pabu-source and .pabu-stage
// folders beside it, by name, so the parent and every folder above it must be
// owned by root and writable only by root, with no symbolic links. The
// Pangolin folder itself is held to the same rule when it exists; a move's
// destination does not exist yet.
func (e helperEnv) stackOwned(stack string) error {
	if err := e.rootOwned(filepath.Dir(stack), false); err != nil {
		return err
	}
	info, err := os.Lstat(stack)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", stack)
	}
	return e.rootOwned(stack, false)
}

func (e helperEnv) checkSelf() error {
	path, err := e.executable()
	if err != nil {
		return err
	}
	return e.rootOwned(path, true)
}

func (e helperEnv) loadConfig() (rootConfig, error) {
	if err := e.rootOwned(e.config, true); err != nil {
		return rootConfig{}, err
	}
	f, err := os.Open(e.config)
	if err != nil {
		return rootConfig{}, err
	}
	defer func() { _ = f.Close() }()
	var config rootConfig
	decoder := json.NewDecoder(io.LimitReader(f, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return rootConfig{}, errors.New("the helper settings are not valid JSON")
	}
	if len(config.Stacks) == 0 || len(config.Stacks) > 8 {
		return rootConfig{}, errors.New("list one to eight Pangolin folders")
	}
	for _, stack := range config.Stacks {
		if !hostcheck.ValidStackPath(stack) {
			return rootConfig{}, errors.New("a listed Pangolin folder is not a plain absolute path")
		}
	}
	return config, nil
}
