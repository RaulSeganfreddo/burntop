package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// All names and keys below are made up. pasted stands for a key that ends up
// in the wrong place: it must never show in an error.
const pasted = "sk-madeup-PASTED-0123456789abcdef"

func writeFile(t *testing.T, content string, perm os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	// The umask would limit the permissions given to WriteFile.
	if err := os.Chmod(path, perm); err != nil {
		t.Fatal(err)
	}
	return path
}

func load(t *testing.T, content string) (Config, error) {
	t.Helper()
	return Load(writeFile(t, content, 0o600))
}

func TestDefaultPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	got, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	base, _ := os.UserConfigDir()
	if want := filepath.Join(base, "burntop", "config.toml"); got != want {
		t.Errorf("DefaultPath() = %q, want %q", got, want)
	}
}

func TestNoFile(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "burntop", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{Default: true, Providers: []Provider{
		{ID: "claude", Name: "Claude Code", Enabled: true, Mode: "auto"},
		{ID: "nanogpt", Name: "NanoGPT", Enabled: true, Mode: "auto", Keys: []Key{{Env: "NANOGPT_API_KEY"}}},
		{ID: "deepseek", Name: "DeepSeek", Enabled: true, Mode: "auto", Keys: []Key{{Env: "DEEPSEEK_API_KEY"}}},
		{ID: "mistral", Name: "Mistral", Enabled: true, Mode: "auto", Keys: []Key{{Env: "MISTRAL_API_KEY"}}},
	}, Dashboard: Dashboard{Theme: "ayu", Background: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestLoad(t *testing.T) {
	got, err := load(t, `
[providers.mistral]
enabled = false
mode = "both"
key_command = ["/usr/bin/madeup-manager", "show", "mistral"]

[providers.nanogpt]
enabled = true
mode = "auto"

[[providers.nanogpt.keys]]
label = "coding"
key_command = ["madeup-manager", "show", "coding"]

[[providers.nanogpt.keys]]
label = "chat"
key_env = "MADEUP_CHAT"
`)
	if err != nil {
		t.Fatal(err)
	}
	want := Config{Providers: []Provider{
		{ID: "claude", Name: "Claude Code", Mode: "auto"},
		{ID: "nanogpt", Name: "NanoGPT", Enabled: true, Mode: "auto", Keys: []Key{
			{Label: "coding", Command: []string{"madeup-manager", "show", "coding"}},
			{Label: "chat", Env: "MADEUP_CHAT"},
		}},
		{ID: "deepseek", Name: "DeepSeek", Mode: "auto"},
		{ID: "mistral", Name: "Mistral", Mode: "both", Keys: []Key{{Command: []string{"/usr/bin/madeup-manager", "show", "mistral"}}}},
	}, Dashboard: Dashboard{Theme: "ayu", Background: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestAProviderWithoutAKeyUsesItsDefaultVariable(t *testing.T) {
	for _, content := range []string{
		"[providers.nanogpt]\n[providers.deepseek]\nmode = \"payg\"\n",
		"[providers]\nnanogpt = {keys = []}\ndeepseek = {mode = \"payg\"}\n",
	} {
		cfg, err := load(t, content)
		if err != nil {
			t.Fatal(err)
		}
		for i, env := range []string{"NANOGPT_API_KEY", "DEEPSEEK_API_KEY"} {
			p := cfg.Providers[i+1]
			if !p.Enabled || !reflect.DeepEqual(p.Keys, []Key{{Env: env}}) {
				t.Errorf("%q: got %+v", content, p)
			}
		}
		if cfg.Default || cfg.Providers[0].Enabled || cfg.Providers[3].Enabled {
			t.Errorf("%q: got %+v", content, cfg)
		}
	}
}

func TestEmptyFileTurnsEverythingOff(t *testing.T) {
	cfg, err := load(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Default || len(cfg.Providers) != 4 {
		t.Fatalf("got %+v", cfg)
	}
	for _, p := range cfg.Providers {
		if p.Enabled {
			t.Errorf("%s is on", p.ID)
		}
	}
}

func TestRejects(t *testing.T) {
	const (
		ds    = "[providers.deepseek]\n"
		entry = "[providers.nanogpt]\n[[providers.nanogpt.keys]]\n"
		good  = "label = \"a\"\nkey_env = \"MADEUP\"\n"
		next  = "[[providers.nanogpt.keys]]\n"

		badEnv  = "deepseek: key_env must be the name of an environment variable: capital letters, digits and underscores"
		badPath = "deepseek: key_command must start with an absolute path or with a program name to look up in PATH"
		badLine = ": syntax error, repeated setting or value of the wrong type"
		unknown = "unknown provider: the known ones are claude, nanogpt, deepseek and mistral"
		lower   = "unknown setting: setting names are lower case"
		noKey   = "claude: it has no key: remove key_env, key_command and keys"
		badPlan = "claude: plan must have 1 to 24 printable characters"
	)
	q := `"` + pasted + `"`
	tests := []struct{ name, content, want string }{
		// Parse errors.
		{"bare line", ds + pasted + "\n", "line 2" + badLine},
		{"unquoted value", ds + "key_env = " + pasted + "\n", "line 2" + badLine},
		{"unterminated string", ds + "\nkey_env = \"" + pasted + "\n", "line 3" + badLine},
		{"wrong type", ds + "enabled = " + q + "\n", "line 2" + badLine},
		{"command as a string", ds + "key_command = " + q + "\n", "line 2" + badLine},
		{"provider as a value", "[providers]\ndeepseek = " + q + "\n", "line 2" + badLine},
		{"repeated setting", ds + pasted + " = 1\n" + pasted + " = 2\n", "line 3" + badLine},
		{"repeated table", "[providers." + pasted + "]\n[providers." + pasted + "]\n", "line 2" + badLine},
		{"unknown setting", ds + pasted + " = 1\n", "line 2: unknown setting"},
		{"unknown setting at the top", pasted + " = " + q + "\n", "line 1: unknown setting"},
		{"unknown table", "[" + pasted + "]\n", "line 1: unknown setting"},
		{"unknown setting in a key", entry + good + pasted + " = 1\n", "line 5: unknown setting"},

		// Names.
		{"unknown provider", "[providers." + pasted + "]\n", unknown},
		{"provider in capitals", "[providers.DeepSeek]\n", unknown},
		{"setting in capitals", ds + "Enabled = false\n", lower},
		{"setting twice with different case", ds + "key_env = \"A\"\nKEY_ENV = \"B\"\n", lower},
		{"capitals in a key", entry + good + "Label = " + q + "\n", lower},

		// Values.
		{"mode", ds + "mode = " + q + "\n", "deepseek: mode must be auto, sub, payg or both"},
		{"empty mode", ds + "mode = \"\"\n", "deepseek: mode must be auto, sub, payg or both"},
		{"key as key_env", ds + "key_env = " + q + "\n", badEnv},
		{"empty key_env", ds + "key_env = \"\"\n", badEnv},
		{"key_env starting with a digit", ds + "key_env = \"1A\"\n", badEnv},
		{"empty key_command", ds + "key_command = []\n", "deepseek: key_command is empty"},
		{"empty program", ds + "key_command = [\"\", " + q + "]\n", "deepseek: key_command is empty"},
		{"relative program", ds + "key_command = [\"./" + pasted + "\"]\n", badPath},
		{"program in home", ds + "key_command = [\"~/" + pasted + "\"]\n", badPath},
		{"both origins", ds + "key_env = " + q + "\nkey_command = [" + q + "]\n", "deepseek: set either key_env or key_command"},
		{"keys for another provider", ds + "[[providers.deepseek.keys]]\n" + good, "deepseek: only nanogpt can have a list of keys"},
		{"keys and key_env", "[providers.nanogpt]\nkey_env = \"A\"\n[[providers.nanogpt.keys]]\n" + good, "nanogpt: set either keys or key_env / key_command, not both"},
		{"empty keys and key_command", "[providers.nanogpt]\nkeys = []\nkey_command = [\"a\"]\n", "nanogpt: set either keys or key_env / key_command, not both"},

		// Entries of keys.
		{"entry without origin", entry + good + next + "label = " + q + "\n", "nanogpt, key 2: set either key_env or key_command"},
		{"entry with both origins", entry + good + "key_command = [" + q + "]\n", "nanogpt, key 1: set either key_env or key_command"},
		{"entry with a key as key_env", entry + "label = \"a\"\nkey_env = " + q + "\n", "nanogpt, key 1: key_env must be"},
		{"no label", entry + "key_env = \"MADEUP\"\n", "nanogpt, key 1: label must have 1 to 24 printable characters"},
		{"key as label", entry + "label = " + q + "\nkey_env = \"MADEUP\"\n", "nanogpt, key 1: label must have"},
		{"control character in label", entry + "label = \"a\\u001bb\"\nkey_env = \"MADEUP\"\n", "nanogpt, key 1: label must have"},
		{"newline in label", entry + "label = \"a\\nb\"\nkey_env = \"MADEUP\"\n", "nanogpt, key 1: label must have"},
		{"direction override in label", entry + "label = \"a\\u202eb\"\nkey_env = \"MADEUP\"\n", "nanogpt, key 1: label must have"},
		{"repeated label", entry + good + next + good, "nanogpt, key 2: label already used by another key"},

		// Claude Code takes no key, and only it takes a plan.
		{"claude with key_env", "[providers.claude]\nkey_env = " + q + "\n", noKey},
		{"claude with key_command", "[providers.claude]\nkey_command = [" + q + "]\n", noKey},
		{"claude with keys", "[providers.claude]\nkeys = []\n", noKey},
		{"plan of another provider", ds + "plan = " + q + "\n", "deepseek: only claude can have a plan"},
		{"usage_command of another provider", ds + "usage_command = false\n", "deepseek: only claude has usage_command"},
		{"usage_command as a string", "[providers.claude]\nusage_command = " + q + "\n", "line 2" + badLine},
		{"empty plan", "[providers.claude]\nplan = \"\"\n", badPlan},
		{"long plan", "[providers.claude]\nplan = " + q + "\n", badPlan},
		{"control character in plan", "[providers.claude]\nplan = \"a\\u001bb\"\n", badPlan},

		// Providers that are off are checked too.
		{"disabled provider", ds + "enabled = false\nkey_env = " + q + "\n", badEnv},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := load(t, tt.content)
			if err == nil {
				t.Fatalf("accepted:\n%s", tt.content)
			}
			if !strings.HasPrefix(err.Error(), tt.want) {
				t.Errorf("got  %q\nwant %q", err, tt.want)
			}
			// Any part of the pasted key would be too much.
			for _, part := range []string{"sk-", "PASTED", "0123", "abcdef"} {
				if strings.Contains(err.Error(), part) {
					t.Errorf("the error repeats the file: %q", err)
				}
			}
		})
	}
}

func TestAcceptsALabelOf24Characters(t *testing.T) {
	label := strings.Repeat("é", 24)
	cfg, err := load(t, "[providers.nanogpt]\nkeys = [{label = \""+label+"\", key_env = \"_A1\"}]\n")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Providers[1].Keys[0].Label; got != label {
		t.Errorf("label = %q", got)
	}
}

func TestRefusesAFileOthersCanChange(t *testing.T) {
	for _, perm := range []os.FileMode{0o620, 0o602, 0o666} {
		_, err := Load(writeFile(t, "", perm))
		if err == nil || !strings.Contains(err.Error(), "chmod 600") {
			t.Errorf("mode %o: got %v", perm, err)
		}
	}
	for _, perm := range []os.FileMode{0o600, 0o644, 0o400} {
		if _, err := Load(writeFile(t, "", perm)); err != nil {
			t.Errorf("mode %o: %v", perm, err)
		}
	}
}

func TestRefusesAFileOfAnotherUser(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("files made by root are always trusted")
	}
	info, err := os.Stat(writeFile(t, "", 0o600))
	if err != nil {
		t.Fatal(err)
	}
	if err := trust(info, os.Getuid()); err != nil {
		t.Errorf("our own file: %v", err)
	}
	// Seen by another user, our file is somebody else's.
	err = trust(info, os.Getuid()+1)
	if err == nil || !strings.Contains(err.Error(), "belongs to another user") {
		t.Errorf("a file of another user: got %v", err)
	}
}

func TestFollowsSymlinks(t *testing.T) {
	link := filepath.Join(t.TempDir(), "config.toml")
	if err := os.Symlink(writeFile(t, "[providers.deepseek]\n", 0o600), link); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(link)
	if err != nil || cfg.Default || !cfg.Providers[2].Enabled {
		t.Errorf("got %+v, %v", cfg, err)
	}
}

func TestRefusesWhatIsNotARegularFile(t *testing.T) {
	pipe := filepath.Join(t.TempDir(), "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{pipe, t.TempDir()} {
		if _, err := Load(path); err == nil || err.Error() != "not a regular file" {
			t.Errorf("Load(%s): %v", path, err)
		}
	}
}

func TestRefusesAHugeFile(t *testing.T) {
	_, err := load(t, strings.Repeat("#", maxSize+1))
	if err == nil || err.Error() != "the file is larger than 1 MiB" {
		t.Errorf("got %v", err)
	}
	if _, err := load(t, strings.Repeat("#", maxSize)); err != nil {
		t.Errorf("a file of the largest size: %v", err)
	}
}

func TestUnreadableFileIsNotAMissingFile(t *testing.T) {
	// A path through a regular file cannot be opened, even by root.
	_, err := Load(filepath.Join(writeFile(t, "", 0o600), "config.toml"))
	if !errors.Is(err, syscall.ENOTDIR) || strings.Contains(err.Error(), "config.toml") {
		t.Errorf("got %v", err)
	}
}

func TestPlan(t *testing.T) {
	cfg, err := load(t, "[providers.claude]\nplan = \"Max 5x\"\n")
	if err != nil {
		t.Fatal(err)
	}
	want := Provider{ID: "claude", Name: "Claude Code", Enabled: true, Mode: "auto", Plan: "Max 5x"}
	if !reflect.DeepEqual(cfg.Providers[0], want) {
		t.Errorf("got %+v, want %+v", cfg.Providers[0], want)
	}
}

func TestEveryProviderHasAHint(t *testing.T) {
	for _, p := range defaults().Providers {
		if p.Hint() == "" {
			t.Errorf("%s has no hint", p.ID)
		}
	}
}

func TestUsageCommandIsOnUnlessTurnedOff(t *testing.T) {
	for content, off := range map[string]bool{
		"[providers.claude]\n":                        false,
		"[providers.claude]\nusage_command = true\n":  false,
		"[providers.claude]\nusage_command = false\n": true,
	} {
		cfg, err := load(t, content)
		if err != nil {
			t.Fatal(err)
		}
		if p := cfg.Providers[0]; !p.Enabled || p.NoUsageCommand != off {
			t.Errorf("%q: got %+v", content, p)
		}
	}
}

func TestTheDashboard(t *testing.T) {
	standard := Dashboard{Theme: "ayu", Background: true}
	for content, want := range map[string]Dashboard{
		"":                       standard,
		"[providers.deepseek]\n": standard,
		"[dashboard]\n":          standard,
		"[dashboard]\ntheme = \"nord\"\nbackground = false\n":       {Theme: "nord"},
		"[providers.deepseek]\n[dashboard]\ntheme = \"terminal\"\n": {Theme: "terminal", Background: true},
	} {
		cfg, err := load(t, content)
		if err != nil || cfg.Dashboard != want {
			t.Errorf("%q: %+v, %v", content, cfg.Dashboard, err)
		}
	}
	// A file that only says how the dashboard looks turns no provider off.
	cfg, err := load(t, "[dashboard]\ntheme = \"nord\"\n")
	want := defaults()
	want.Dashboard.Theme = "nord"
	if err != nil || !reflect.DeepEqual(cfg, want) {
		t.Errorf("%+v, %v", cfg, err)
	}

	// An empty list of providers turns them all off, with or without a theme.
	for _, content := range []string{"[providers]\n", "[providers]\n[dashboard]\ntheme = \"nord\"\n", "providers = {}\n[dashboard]\n"} {
		cfg, err := load(t, content)
		if err != nil || cfg.Default || slices.ContainsFunc(cfg.Providers, func(p Provider) bool { return p.Enabled }) {
			t.Errorf("%q: %+v, %v", content, cfg, err)
		}
	}

	const themes = "dashboard: theme must be ayu, catppuccin, dracula, gruvbox, monokai, nord, tokyo-night or terminal"
	for content, want := range map[string]string{
		"[dashboard]\ntheme = \"made-up\"\n": themes,
		"[dashboard]\ntheme = \"\"\n":        themes,
		"[dashboard]\ntheme = \"Ayu\"\n":     themes,
		"[dashboard]\nmadeup = 1\n":          "line 2: unknown setting",
		"[dashboard]\nbackground = \"no\"\n": "line 2: syntax error, repeated setting or value of the wrong type",
		"[Dashboard]\n":                      "unknown setting: setting names are lower case",
	} {
		if _, err := load(t, content); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", content, err, want)
		}
	}
}
