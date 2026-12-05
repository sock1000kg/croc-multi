package multidirect

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	t.Setenv("CROC_SECRET", "parent-secret")
	t.Setenv("CROC_RELAY", "parent.example:9009")
	t.Setenv("CROC_CONFIG_DIR", "/parent/config")
	tmp := filepath.Join("tmp", "child")
	status := "CROC_MULTI_STATUS_FILE=" + filepath.Join(tmp, statusFileName)
	tests := []struct {
		name     string
		o        Options
		receive  bool
		args     []string
		env      []string // must be present
		noEnv    []string // names that must be absent
		wantFail bool
	}{
		{
			name:  "sender, public relay, no exclusions",
			o:     Options{Secret: "s3cret-code", Paths: []string{"a.txt", "dir"}},
			args:  []string{"--yes", "--no-update-check", "--ignore-stdin", "--quiet", "send", "a.txt", "dir"},
			env:   []string{"CROC_SECRET=s3cret-code", "CROC_CONFIG_DIR=" + tmp, status},
			noEnv: []string{"CROC_PASS", "CROC_RELAY"},
		},
		{
			name: "sender, local relay, exclusions",
			o: Options{Secret: "s3cret-code", Relay: "127.0.0.1:9009", RelayPass: "pw",
				Paths: []string{"dir", "-odd"}, Exclusions: []string{"dir/fifo", "dir/link"}},
			args: []string{"--yes", "--no-update-check", "--ignore-stdin", "--quiet", "--relay", "127.0.0.1:9009",
				"send", "--exclude-file", "dir/fifo,dir/link", "dir", "." + string(filepath.Separator) + "-odd"},
			env: []string{"CROC_SECRET=s3cret-code", "CROC_PASS=pw", status},
		},
		{
			name:    "receiver",
			o:       Options{Secret: "s3cret-code", OutDir: "out"},
			receive: true,
			args:    []string{"--yes", "--no-update-check", "--ignore-stdin", "--quiet", "--overwrite", "--out", "out"},
			env:     []string{"CROC_SECRET=s3cret-code", "CROC_CONFIG_DIR=" + tmp},
			noEnv:   []string{"CROC_MULTI_STATUS_FILE", "CROC_PASS", "CROC_RELAY"},
		},
		{
			name:    "receiver, debug",
			o:       Options{Secret: "s3cret-code", OutDir: "out", Debug: true},
			receive: true,
			args:    []string{"--yes", "--no-update-check", "--ignore-stdin", "--debug", "--overwrite", "--out", "out"},
		},
		{
			name:     "comma in an exclusion",
			o:        Options{Secret: "x", Paths: []string{"dir"}, Exclusions: []string{"dir/a,b"}},
			wantFail: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd, err := command(context.Background(), "/bin/croc", tmp, tc.o, tc.receive)
			if tc.wantFail {
				if err == nil {
					t.Fatal("want an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cmd.Path != "/bin/croc" || !slices.Equal(cmd.Args[1:], tc.args) {
				t.Fatalf("command:\n got %s %q\nwant /bin/croc %q", cmd.Path, cmd.Args[1:], tc.args)
			}
			// The secret is never on the command line.
			for _, a := range cmd.Args {
				if strings.Contains(a, tc.o.Secret) || (tc.o.RelayPass != "" && strings.Contains(a, tc.o.RelayPass)) {
					t.Fatalf("secret on the command line: %q", cmd.Args)
				}
			}
			for _, want := range tc.env {
				if !slices.Contains(cmd.Env, want) {
					t.Errorf("env lacks %s", want)
				}
			}
			for _, kv := range cmd.Env {
				name, _, _ := strings.Cut(kv, "=")
				if slices.Contains(tc.noEnv, name) {
					t.Errorf("env has %s", kv)
				}
				switch kv {
				case "CROC_SECRET=parent-secret", "CROC_RELAY=parent.example:9009", "CROC_CONFIG_DIR=/parent/config":
					t.Errorf("parent's %s reached the child", kv)
				}
			}
			if cmd.WaitDelay != waitDelay || cmd.Cancel == nil {
				t.Errorf("lifetime: WaitDelay %v, Cancel set %v", cmd.WaitDelay, cmd.Cancel != nil)
			}
		})
	}
}

func TestChildEnvIgnoresCase(t *testing.T) {
	got := childEnv([]string{"croc_secret=a", "PATH=/bin", "Croc_Relay=b"})
	if !slices.Equal(got, []string{"PATH=/bin"}) {
		t.Fatalf("childEnv: %q", got)
	}
}

func TestReadStatus(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, statusFileName)
	if _, ok := readStatus(p); ok {
		t.Fatal("missing file parsed")
	}
	for _, bad := range []string{"", `{"path":"lan","by`} {
		writeFile(t, p, bad)
		if _, ok := readStatus(p); ok {
			t.Fatalf("%q parsed", bad)
		}
	}
	writeFile(t, p, `{"path":"direct","bytes":42}`)
	if s, ok := readStatus(p); !ok || s != (Status{Path: "direct", Bytes: 42}) {
		t.Fatalf("readStatus: %+v %v", s, ok)
	}
}
