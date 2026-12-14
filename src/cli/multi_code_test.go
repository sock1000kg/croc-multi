package cli

import (
	"strings"
	"testing"

	"github.com/schollz/croc/v11/internal/cli"
	"github.com/schollz/croc/v11/src/multisend"
)

func TestResolveMultiReceiveCode(t *testing.T) {
	tests := []struct {
		name        string
		goos        string
		arg, env    string
		classic     bool
		wantCode    string
		wantRefused bool
	}{
		{"env wins", "linux", "", "env-code", false, "env-code", false},
		{"env wins over arg", "linux", "arg-code", "env-code", false, "env-code", false},
		{"arg refused on unix", "linux", "arg-code", "", false, "", true},
		{"arg refused on mac", "darwin", "arg-code", "", false, "", true},
		{"arg allowed in classic", "linux", "arg-code", "", true, "arg-code", false},
		{"arg allowed on windows", "windows", "arg-code", "", false, "arg-code", false},
		{"nothing: prompt", "linux", "", "", false, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, refused := resolveMultiReceiveCode(tt.goos, tt.arg, tt.env, tt.classic)
			if code != tt.wantCode || refused != tt.wantRefused {
				t.Fatalf("got (%q, %v), want (%q, %v)", code, refused, tt.wantCode, tt.wantRefused)
			}
		})
	}
}

func TestMaxDirectFlagDefaultAndValidation(t *testing.T) {
	app := newApp()
	var got *cli.IntFlag
	for _, cmd := range app.Commands {
		if cmd.Name != "send" {
			continue
		}
		for _, f := range cmd.Flags {
			if flag, ok := f.(*cli.IntFlag); ok && flag.Name == "max-direct" {
				got = flag
				break
			}
		}
	}
	if got == nil {
		t.Fatal("send command missing --max-direct IntFlag")
	}
	if got.Value != multisend.DefaultMaxDirect {
		t.Fatalf("--max-direct default = %d, want %d", got.Value, multisend.DefaultMaxDirect)
	}

	err := app.Run([]string{"croc", "send", "--receivers", "2", "--max-direct", "-1", "somefile"})
	if err == nil || !strings.Contains(err.Error(), "--max-direct must be >= 0") {
		t.Fatalf("got err=%v, want --max-direct validation error", err)
	}
}
