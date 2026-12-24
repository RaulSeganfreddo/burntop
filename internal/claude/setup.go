package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/RaulSeganfreddo/burntop/internal/store"
)

// What tells that a status line command already goes through burntop.
const ingestArgs = "ingest claude-statusline"

// SetupOptions replaces the outside world in tests. The zero value uses the
// real one.
type SetupOptions struct {
	Program string // the path of burntop
}

// The settings file belongs to the user and can hold secrets: no error quotes
// it.
var errNotObject = errors.New("the file is not a valid JSON object: nothing was changed")

// Setup puts burntop in the status line command of Claude Code, after asking.
// Only the bytes of that command change.
func Setup(stdin io.Reader, stdout io.Writer, opts SetupOptions) error {
	program, err := programPath(opts.Program)
	if err != nil {
		return err
	}
	path, err := settingsPath()
	if err != nil {
		return err
	}
	old, perm, exists, err := readSettings(path)
	if err != nil {
		return err
	}
	text := old
	if !exists {
		text = []byte("{}\n")
	}
	change, err := edit(text, program)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if change.updated == nil {
		fmt.Fprintf(stdout, "Already set up: the status line command in %s goes through burntop.\n", path)
		warnIfOff(stdout)
		return nil
	}

	fmt.Fprintf(stdout, "File: %s\n\n", path)
	if change.before == "" {
		fmt.Fprint(stdout, "statusLine before: not set\n\n")
	} else {
		fmt.Fprintf(stdout, "statusLine before:\n%s\n\n", change.before)
	}
	fmt.Fprintf(stdout, "statusLine after:\n%s\n\nApply this change? [y/N] ", change.after)

	answer, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("read the answer: %w", err)
	}
	if answer = strings.TrimSpace(answer); answer != "y" && answer != "yes" {
		fmt.Fprintln(stdout, "\nNothing changed.")
		return nil
	}

	// The answer may have taken long, and the file is not only ours.
	again, err := settingsPath()
	if err != nil {
		return err
	}
	current, _, stillExists, err := readSettings(path)
	if err != nil {
		return err
	}
	if again != path || stillExists != exists || !bytes.Equal(current, old) {
		return fmt.Errorf("%s changed meanwhile: nothing was changed, run the command again", path)
	}

	backup := ""
	if exists {
		if backup, err = saveCopy(old); err != nil {
			return fmt.Errorf("save a copy, nothing was changed: %w", err)
		}
	}
	if err := replace(path, change.updated, perm); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if exists {
		fmt.Fprintf(stdout, "\nDone. The old file was copied to %s\nTo undo: cp %s %s\n", backup, shellWord(backup), shellWord(path))
	} else {
		fmt.Fprintf(stdout, "\nDone. The file was created.\nTo undo: rm %s\n", shellWord(path))
	}
	warnIfOff(stdout)
	return nil
}

// warnIfOff tells the user if burntop would not save what it now receives. It
// never writes its own configuration.
func warnIfOff(w io.Writer) {
	on, path, err := enabled()
	switch {
	case err != nil:
		fmt.Fprintf(w, "\nNothing will be saved until this is fixed:\n%s: %v\n", path, err)
	case !on:
		fmt.Fprintf(w, "\nClaude Code is turned off in burntop, so nothing will be saved. To turn it on,\n"+
			"add these lines to %s\n(or set enabled = true, if it has them already):\n\n[providers.claude]\nenabled = true\n", path)
	}
}

// programPath returns the path to write in the settings.
func programPath(program string) (string, error) {
	if program == "" {
		var err error
		if program, err = os.Executable(); err != nil {
			return "", fmt.Errorf("find the path of burntop: %w", err)
		}
	}
	if temporary(program) {
		return "", fmt.Errorf("%s is a temporary program, as made by go run, and it will disappear: build or install burntop first", program)
	}
	return program, nil
}

// Everyone can write in these, so when burntop is gone another user could put a
// program in its place.
var sharedDirs = []string{"/tmp", "/var/tmp", "/dev/shm"}

func temporary(program string) bool {
	dirs := append([]string{os.TempDir()}, sharedDirs...)
	if real, err := filepath.EvalSymlinks(dirs[0]); err == nil {
		dirs = append(dirs, real)
	}
	inside := slices.ContainsFunc(dirs, func(dir string) bool {
		rel, err := filepath.Rel(dir, program)
		return err == nil && filepath.IsLocal(rel)
	})
	// go run can also start a program that it keeps in the build cache.
	return inside || slices.ContainsFunc(strings.Split(program, "/"), func(name string) bool {
		return strings.HasPrefix(name, "go-build")
	})
}

// settingsPath returns the settings file of Claude Code, following symlinks.
func settingsPath() (string, error) {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, ".claude")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if info, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("Claude Code was not found: there is no directory %s", dir)
	} else if err != nil {
		return "", err
	} else if !info.IsDir() {
		return "", fmt.Errorf("Claude Code was not found: %s is not a directory", dir)
	}
	return target(filepath.Join(dir, "settings.json"))
}

// target follows symlinks, also one to a file that does not exist yet.
func target(path string) (string, error) {
	for range 40 {
		// Resolve the directory first: joining paths removes "..", which is
		// wrong after a link.
		dir, name := filepath.Split(path)
		dir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", err
		}
		path = filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) || err == nil && info.Mode()&fs.ModeSymlink == 0 {
			return path, nil
		}
		if err != nil {
			return "", err
		}
		next, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(next) {
			next = dir + "/" + next
		}
		path = next
	}
	return "", fmt.Errorf("%s: too many symbolic links", path)
}

// readSettings returns the content and permissions of the file. A new file can
// be read only by the user.
func readSettings(path string) (data []byte, perm fs.FileMode, exists bool, err error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0o600, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, false, fmt.Errorf("%s is not a regular file", path)
	}
	data, err = os.ReadFile(path)
	return data, info.Mode().Perm(), true, err
}

// change is an edit of the settings. updated is nil if there is nothing to do.
type change struct {
	updated       []byte
	before, after string // the statusLine as written in the file
}

// member is a member of a JSON object, with where its value is.
type member struct {
	name       string
	start, end int
}

// members lists the members of the object in data, repeated ones too.
func members(data []byte) ([]member, error) {
	if !json.Valid(data) {
		return nil, errNotObject
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errNotObject
	}
	var all []member
	for dec.More() {
		t, err := dec.Token()
		name, ok := t.(string)
		if err != nil || !ok {
			return nil, errNotObject
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil, errNotObject
		}
		end := int(dec.InputOffset())
		all = append(all, member{name, end - len(value), end})
	}
	return all, nil
}

// find returns the only member with that name, or nil if there is none.
func find(all []member, name string) (*member, error) {
	var found *member
	for i := range all {
		if all[i].name != name {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("%q appears twice: nothing was changed", name)
		}
		found = &all[i]
	}
	return found, nil
}

// wrapped matches a command written by an earlier setup, with the path of
// burntop as its first group.
var wrapped = regexp.MustCompile(`^([A-Za-z0-9_./+-]+|'(?:[^']|'\\'')*') ` + ingestArgs + `(?: --then |$)`)

// edit puts program in the status line command of the settings in data.
func edit(data []byte, program string) (change, error) {
	top, err := members(data)
	if err != nil {
		return change{}, err
	}
	line, err := find(top, "statusLine")
	if err != nil {
		return change{}, err
	}
	command := shellWord(program) + " " + ingestArgs

	var c change
	if line == nil {
		c.updated = insert(data, top, command)
	} else {
		c.before = string(data[line.start:line.end])
		value := data[line.start:line.end]
		unsupported := errors.New(`statusLine is not of type "command" with a command: nothing was changed`)
		inner, err := members(value)
		if err != nil {
			return change{}, unsupported
		}
		kind, err := find(inner, "type")
		if err != nil {
			return change{}, err
		}
		old, err := find(inner, "command")
		if err != nil {
			return change{}, err
		}
		var kindName, oldCommand *string
		if kind == nil || old == nil ||
			json.Unmarshal(value[kind.start:kind.end], &kindName) != nil || kindName == nil || *kindName != "command" ||
			json.Unmarshal(value[old.start:old.end], &oldCommand) != nil || oldCommand == nil {
			return change{}, unsupported
		}
		if strings.ContainsRune(*oldCommand, 0) {
			return change{}, unsupported
		}
		if m := wrapped.FindStringSubmatch(*oldCommand); m != nil && m[1] != shellWord(program) {
			// burntop was somewhere else: only its path changes.
			command = shellWord(program) + strings.TrimPrefix(*oldCommand, m[1])
		} else if strings.Contains(*oldCommand, ingestArgs) {
			return change{}, nil
		} else {
			command += " --then " + quote(*oldCommand)
		}
		c.updated = slices.Concat(data[:line.start+old.start], []byte(jsonString(command)), data[line.start+old.end:])
	}

	after, err := checkEdit(data, c.updated, command)
	if err != nil {
		return change{}, err
	}
	c.after = after
	return c, nil
}

// insert adds a statusLine to an object that has none, in the style of the
// object.
func insert(data []byte, top []member, command string) []byte {
	newline := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		newline = "\r\n"
	}
	open := bytes.IndexByte(data, '{') + 1
	indent, oneLine := "  ", false
	if len(top) > 0 {
		rest := data[open:]
		space := rest[:len(rest)-len(bytes.TrimLeft(rest, " \t\r\n"))]
		if i := bytes.LastIndexByte(space, '\n'); i >= 0 {
			indent = string(space[i+1:])
		} else {
			oneLine = true
		}
	}

	added := `"statusLine": {` + newline +
		indent + indent + `"type": "command",` + newline +
		indent + indent + `"command": ` + jsonString(command) + newline +
		indent + "}"
	if len(top) == 0 {
		// Between the braces there is only space.
		end := bytes.LastIndexByte(data, '}')
		return slices.Concat(data[:open], []byte(newline+indent+added+newline), data[end:])
	}
	if oneLine {
		added = ` "statusLine": {"type": "command", "command": ` + jsonString(command) + `}`
	} else {
		added = newline + indent + added
	}
	at := top[len(top)-1].end
	return slices.Concat(data[:at], []byte(","+added), data[at:])
}

// checkEdit makes sure that only the command differs between the two documents,
// and returns the new statusLine as written.
func checkEdit(before, after []byte, command string) (string, error) {
	failed := errors.New("cannot edit the file safely: nothing was changed")
	decode := func(data []byte) (map[string]any, error) {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		var doc map[string]any
		return doc, dec.Decode(&doc)
	}
	want, errBefore := decode(before)
	got, errAfter := decode(after)
	if errBefore != nil || errAfter != nil {
		return "", failed
	}
	if line, ok := want["statusLine"].(map[string]any); ok {
		line["command"] = command
	} else {
		want["statusLine"] = map[string]any{"type": "command", "command": command}
	}
	top, err := members(after)
	if err != nil || !reflect.DeepEqual(want, got) {
		return "", failed
	}
	line, err := find(top, "statusLine")
	if err != nil || line == nil {
		return "", failed
	}
	return string(after[line.start:line.end]), nil
}

// jsonString encodes s, leaving &, < and > as they are.
func jsonString(s string) string {
	var out strings.Builder
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	// A string can always be encoded.
	_ = enc.Encode(s)
	return strings.TrimSuffix(out.String(), "\n")
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./+-]+$`)

// shellWord quotes s only if the shell needs it.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return quote(s)
}

// quote makes s one word for the shell, whatever it contains.
func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// saveCopy writes data in a new file that only the user can read, next to the
// database. Next to the settings it could end up in a repository of dotfiles,
// with the secrets it can hold.
func saveCopy(data []byte) (string, error) {
	database, err := store.DefaultPath()
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(database)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	for n := 1; ; n++ {
		name := filepath.Join(dir, fmt.Sprintf("claude-settings-%d.json", n))
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		return name, write(f, data, 0o600)
	}
}

// replace puts data in the file at path all at once: a reader sees either the
// old content or the new one.
func replace(path string, data []byte, perm fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*.tmp")
	if err != nil {
		return err
	}
	// After the rename there is nothing left to remove.
	defer os.Remove(f.Name())
	if err := write(f, data, perm); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// write fills a new file, gives it exactly perm and closes it.
func write(f *os.File, data []byte, perm fs.FileMode) error {
	_, err := f.Write(data)
	return errors.Join(err, f.Chmod(perm), f.Sync(), f.Close())
}
