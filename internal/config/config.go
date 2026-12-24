// Package config reads the file that says which providers are on, where each
// API key comes from and how the dashboard looks. The file holds no keys.
//
// No error repeats anything from the file: a key pasted in the wrong place
// must not end up on the screen or in a report.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
)

const (
	maxSize  = 1 << 20
	maxLabel = 24
)

// Themes are the colour themes of the dashboard, in the order it goes through
// them. The first one is used if none is set.
var Themes = []string{"ayu", "catppuccin", "dracula", "gruvbox", "monokai", "nord", "tokyo-night", "terminal"}

// Config is what the user asked for.
type Config struct {
	// Default is set if there is no file, or none of its settings are about
	// providers: these are the built-in ones.
	Default   bool
	Providers []Provider // fixed order: claude, nanogpt, deepseek, mistral
	Dashboard Dashboard
}

// Dashboard is how the dashboard looks.
type Dashboard struct {
	Theme      string // one of Themes
	Background bool   // the theme paints its background
}

// Provider is the settings of one provider.
type Provider struct {
	ID      string
	Name    string // as shown to the user
	Enabled bool
	Mode    string // auto, sub, payg or both
	Keys    []Key  // at least one if the provider is enabled and takes a key
	Plan    string // for a provider that does not report its own
	// NoUsageCommand keeps collect from asking Claude Code for its limits.
	NoUsageCommand bool
}

// The fixed facts about a provider. One without env takes no key: its values
// are not read by burntop but sent to it, and hint says how.
type knownProvider struct{ id, name, env, hint string }

const collectHint = "run burntop collect"

var known = []knownProvider{
	{"claude", "Claude Code", "", "run burntop setup claude, then use Claude Code"},
	{"nanogpt", "NanoGPT", "NANOGPT_API_KEY", collectHint},
	{"deepseek", "DeepSeek", "DEEPSEEK_API_KEY", collectHint},
	{"mistral", "Mistral", "MISTRAL_API_KEY", collectHint},
}

// Hint tells the user how to get the first values of the provider.
func (p Provider) Hint() string {
	for _, k := range known {
		if k.id == p.ID {
			return k.hint
		}
	}
	return ""
}

var (
	modes   = []string{"auto", "sub", "payg", "both"}
	envName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)
)

// The layout of the file. Pointers and nil slices tell a setting that is
// missing from one that is empty.
type file struct {
	Providers map[string]fileProvider `toml:"providers"`
	Dashboard *fileDashboard          `toml:"dashboard"`
	// listed is set if there is a table of providers, even an empty one.
	listed bool
}

type fileDashboard struct {
	Theme      *string `toml:"theme"`
	Background *bool   `toml:"background"`
}

type fileProvider struct {
	Enabled      *bool   `toml:"enabled"`
	Mode         *string `toml:"mode"`
	Plan         *string `toml:"plan"`
	UsageCommand *bool   `toml:"usage_command"`
	keyOrigin
	Keys []fileKey `toml:"keys"`
}

type fileKey struct {
	Label string `toml:"label"`
	keyOrigin
}

type keyOrigin struct {
	KeyEnv     *string  `toml:"key_env"`
	KeyCommand []string `toml:"key_command"`
}

// DefaultPath is where the configuration file is looked for.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "burntop", "config.toml"), nil
}

// Load reads and checks the file at path. A missing file gives the default
// configuration: every provider on, with its key, if any, in the usual
// variable. So does a file with settings for the dashboard only, apart from
// those.
func Load(path string) (Config, error) {
	data, err := read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return defaults(), nil
	}
	if err != nil {
		return Config{}, err
	}
	f, err := parse(data)
	if err != nil {
		return Config{}, err
	}

	var cfg Config
	dashboard, err := f.Dashboard.settings()
	if err != nil {
		return Config{}, err
	}
	if f.Dashboard != nil && !f.listed {
		cfg = defaults()
		cfg.Dashboard = dashboard
		return cfg, nil
	}
	cfg.Dashboard = dashboard
	for _, k := range known {
		p := Provider{ID: k.id, Name: k.name, Mode: "auto"}
		if settings, ok := f.Providers[k.id]; ok {
			if p, err = settings.provider(k); err != nil {
				return Config{}, err
			}
		}
		cfg.Providers = append(cfg.Providers, p)
	}
	return cfg, nil
}

// settings checks the table of the dashboard, which can be missing.
func (d *fileDashboard) settings() (Dashboard, error) {
	out := Dashboard{Theme: Themes[0], Background: true}
	if d == nil {
		return out, nil
	}
	if d.Theme != nil {
		if !slices.Contains(Themes, *d.Theme) {
			last := len(Themes) - 1
			return Dashboard{}, fmt.Errorf("dashboard: theme must be %s or %s", strings.Join(Themes[:last], ", "), Themes[last])
		}
		out.Theme = *d.Theme
	}
	if d.Background != nil {
		out.Background = *d.Background
	}
	return out, nil
}

func defaults() Config {
	cfg := Config{Default: true, Dashboard: Dashboard{Theme: Themes[0], Background: true}}
	for _, k := range known {
		p := Provider{ID: k.id, Name: k.name, Enabled: true, Mode: "auto"}
		if k.env != "" {
			p.Keys = []Key{{Env: k.env}}
		}
		cfg.Providers = append(cfg.Providers, p)
	}
	return cfg
}

// read returns the content of the file, after checking that it is safe to
// obey: it can make burntop run programs.
func read(path string) ([]byte, error) {
	// Without O_NONBLOCK, opening a named pipe would wait for a writer.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, cannotRead(err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, cannotRead(err)
	}
	if err := trust(info, os.Getuid()); err != nil {
		return nil, err
	}

	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, cannotRead(err)
	}
	if len(data) > maxSize {
		return nil, errors.New("the file is larger than 1 MiB")
	}
	return data, nil
}

// trust refuses a file that somebody other than user uid or root could have
// written. An owner can always change a file, whatever its permissions.
func trust(info fs.FileInfo, uid int) error {
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || (stat.Uid != 0 && int(stat.Uid) != uid) {
		return errors.New("this file belongs to another user, and it can run programs")
	}
	if info.Mode().Perm()&0o022 != 0 {
		return errors.New("other users can change this file, and it can run programs: run chmod 600 on it")
	}
	return nil
}

// cannotRead drops the path from the error: the caller shows it already.
func cannotRead(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return fmt.Errorf("cannot read the file: %w", err)
}

// parse decodes the file. The messages of the TOML library quote the file, so
// only the line number is taken from them.
func parse(data []byte) (file, error) {
	var f file
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		var unknown *toml.StrictMissingError
		if errors.As(err, &unknown) && len(unknown.Errors) > 0 {
			line, _ := unknown.Errors[0].Position()
			return file{}, fmt.Errorf("line %d: unknown setting", line)
		}
		var bad *toml.DecodeError
		if errors.As(err, &bad) {
			line, _ := bad.Position()
			return file{}, fmt.Errorf("line %d: syntax error, repeated setting or value of the wrong type", line)
		}
		return file{}, errors.New("the file is not valid TOML")
	}

	for name := range f.Providers {
		if !slices.ContainsFunc(known, func(k knownProvider) bool { return k.id == name }) {
			return file{}, errors.New("unknown provider: the known ones are claude, nanogpt, deepseek and mistral")
		}
	}

	// The library matches setting names regardless of case, so key_env and
	// KEY_ENV could both be set, one silently replacing the other.
	var names map[string]any
	if err := toml.Unmarshal(data, &names); err != nil {
		return file{}, errors.New("the file is not valid TOML")
	}
	if hasCapitals(names) {
		return file{}, errors.New("unknown setting: setting names are lower case")
	}
	_, f.listed = names["providers"]
	return f, nil
}

func hasCapitals(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		for name, child := range value {
			if name != strings.ToLower(name) || hasCapitals(child) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(value, hasCapitals)
	}
	return false
}

// provider checks the settings of a provider that is in the file.
func (s fileProvider) provider(k knownProvider) (Provider, error) {
	id := k.id
	p := Provider{ID: id, Name: k.name, Enabled: s.Enabled == nil || *s.Enabled, Mode: "auto"}
	fail := func(problem string) (Provider, error) {
		return Provider{}, fmt.Errorf("%s: %s", id, problem)
	}
	if s.Mode != nil {
		if !slices.Contains(modes, *s.Mode) {
			return fail("mode must be auto, sub, payg or both")
		}
		p.Mode = *s.Mode
	}

	if s.Plan != nil {
		switch {
		case id != "claude":
			return fail("only claude can have a plan: the others report theirs")
		case !validLabel(*s.Plan):
			return fail(fmt.Sprintf("plan must have 1 to %d printable characters", maxLabel))
		}
		p.Plan = *s.Plan
	}
	if s.UsageCommand != nil {
		if id != "claude" {
			return fail("only claude has usage_command")
		}
		p.NoUsageCommand = !*s.UsageCommand
	}

	direct := s.KeyEnv != nil || s.KeyCommand != nil
	if k.env == "" {
		if direct || s.Keys != nil {
			return fail("it has no key: remove key_env, key_command and keys")
		}
		return p, nil
	}
	switch {
	case s.Keys != nil && id != "nanogpt":
		return fail("only nanogpt can have a list of keys")
	case s.Keys != nil && direct:
		return fail("set either keys or key_env / key_command, not both")
	case direct:
		key, problem := s.key()
		if problem != "" {
			return fail(problem)
		}
		p.Keys = []Key{key}
	}

	labels := map[string]bool{}
	for i, entry := range s.Keys {
		key, problem := entry.key()
		switch {
		case problem != "":
		case !validLabel(entry.Label):
			problem = fmt.Sprintf("label must have 1 to %d printable characters", maxLabel)
		case labels[entry.Label]:
			problem = "label already used by another key"
		}
		if problem != "" {
			return Provider{}, fmt.Errorf("%s, key %d: %s", id, i+1, problem)
		}
		labels[entry.Label] = true
		key.Label = entry.Label
		p.Keys = append(p.Keys, key)
	}

	if len(p.Keys) == 0 {
		p.Keys = []Key{{Env: k.env}}
	}
	return p, nil
}

// key checks where a key comes from. The second result is what is wrong.
func (o keyOrigin) key() (Key, string) {
	switch {
	case (o.KeyEnv == nil) == (o.KeyCommand == nil):
		return Key{}, "set either key_env or key_command"
	case o.KeyEnv != nil:
		if !envName.MatchString(*o.KeyEnv) {
			return Key{}, "key_env must be the name of an environment variable: capital letters, digits and underscores"
		}
		return Key{Env: *o.KeyEnv}, ""
	case len(o.KeyCommand) == 0 || o.KeyCommand[0] == "":
		return Key{}, "key_command is empty"
	case strings.Contains(o.KeyCommand[0], "/") && !filepath.IsAbs(o.KeyCommand[0]):
		return Key{}, "key_command must start with an absolute path or with a program name to look up in PATH"
	}
	return Key{Command: o.KeyCommand}, ""
}

// validLabel accepts only what is safe to print on a terminal.
func validLabel(label string) bool {
	n := utf8.RuneCountInString(label)
	return n >= 1 && n <= maxLabel &&
		!strings.ContainsFunc(label, func(r rune) bool { return !unicode.IsPrint(r) })
}
