package fakeclaude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Which hooks a session runs, and what of their answers counts.
//
// As Claude Code does, a session runs only what is registered: by the hooks of
// its --settings file and of the plugins in CLAUDE_CODE_PLUGIN_DIRS, read when
// the session starts. What runs is always Session.Command, once for an event
// however many entries take it; the command that an entry names is not looked
// at, nor its time limit, nor whether it runs beside the turn (async): the
// stand-in waits for each. One hook is apart: an entry of PreToolUse that runs the
// program with another word than the event may write the tool's input (writeInput).
// One with asyncRewake runs beside the session, with its own command and time limit (wake.go).
// Of a --settings file nothing else is read but
// disableAllHooks, crossSessionInbound and env, whose variables go before those of the
// process, in the session and in all that it runs.

// HookOn is one hook that is registered: its event, its matcher, "" for all, and the
// word it runs the program with where that is not the event.
type HookOn struct {
	Event   string `json:"event"`
	Matcher string `json:"matcher,omitempty"`
	Word    string `json:"word,omitempty"`
	// Rewake is set for one with asyncRewake.
	Rewake *Rewake `json:"rewake,omitempty"`
}

// envSettings hands a service's --settings to its session, which takes it out of
// its environment at once.
const envSettings = "FAKECLAUDE_SETTINGS"

// envMode hands it the --permission-mode in the same way.
const envMode = "FAKECLAUDE_MODE"

// envPlugins names the folders of plugins that Claude Code loads.
const envPlugins = "CLAUDE_CODE_PLUGIN_DIRS"

// hooksFile is what is read of a settings file and of a plugin's hooks file.
type hooksFile struct {
	Off     bool              `json:"disableAllHooks"`
	Inbound string            `json:"crossSessionInbound"`
	Env     map[string]string `json:"env"`
	Hooks   map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
			Rewake  bool     `json:"asyncRewake"`
			Timeout int      `json:"timeout"`
		} `json:"hooks"`
	} `json:"hooks"`
}

// readSettings reads the value of --settings, a file or the JSON itself.
func readSettings(value string) (hooksFile, error) {
	var f hooksFile
	b := []byte(value)
	if !strings.HasPrefix(strings.TrimSpace(value), "{") {
		var err error
		if b, err = os.ReadFile(value); err != nil {
			return f, err
		}
	}
	return f, json.Unmarshal(b, &f)
}

// readHooks is what a session has registered: by its settings and by its plugins,
// the folders of envPlugins, and where neither names a hook, by what the test says.
func readHooks(settings, plugins string, named []HookOn) []HookOn {
	var files []hooksFile
	if settings != "" {
		f, _ := readSettings(settings)
		if f.Off {
			return nil
		}
		files = append(files, f)
	}
	for _, dir := range filepath.SplitList(plugins) {
		if f, err := readSettings(filepath.Join(dir, "hooks", "hooks.json")); err == nil {
			files = append(files, f)
		}
	}
	var out []HookOn
	for _, f := range files {
		for event, entries := range f.Hooks {
			for _, e := range entries {
				on := HookOn{Event: event, Matcher: e.Matcher}
				if len(e.Hooks) == 1 && len(e.Hooks[0].Args) > 0 {
					if word := e.Hooks[0].Args[len(e.Hooks[0].Args)-1]; word != event {
						on.Word = word
					}
				}
				if len(e.Hooks) == 1 && e.Hooks[0].Rewake {
					h := e.Hooks[0]
					on.Rewake = &Rewake{Run: append([]string{h.Command}, h.Args...), Seconds: h.Timeout}
				}
				out = append(out, on)
			}
		}
	}
	if len(out) == 0 {
		return named
	}
	return out
}

// matched is the field of a hook's input that its matcher is held against (the
// hooks reference); an event that is not here runs whatever its matcher is.
var matched = map[string]string{"PreToolUse": "tool_name", "PostToolUse": "tool_name", "PermissionRequest": "tool_name",
	"Notification": "notification_type", "SessionStart": "source", "SessionEnd": "reason", "StopFailure": "error"}

// names is a matcher of names, divided by | or a comma; one with any other
// character is a regular expression that need not match the whole (the hooks
// reference).
var names = regexp.MustCompile(`^[A-Za-z0-9_\- ,|]*$`)

// takes says whether the hook runs for event with that input.
func (h HookOn) takes(event string, in map[string]any) bool {
	field := matched[event]
	if h.Event != event || h.Matcher == "" || h.Matcher == "*" || field == "" {
		return h.Event == event
	}
	value, _ := in[field].(string)
	if names.MatchString(h.Matcher) {
		return slices.ContainsFunc(strings.FieldsFunc(h.Matcher, func(r rune) bool { return r == '|' || r == ',' }),
			func(name string) bool { return strings.TrimSpace(name) == value })
	}
	re, err := regexp.Compile(h.Matcher)
	return err == nil && re.MatchString(value)
}

// hookAnswer is what came of an event's hook. The texts are of an answer that
// counts: the hook exited 0 and Claude Code would read what it wrote.
type hookAnswer struct {
	ran     bool // the event is registered
	code    int  // the exit code, -1 when the program did not start
	context string
	display string
}

// hookSaid is what is read of a hook's answer.
type hookSaid struct {
	Message  string `json:"systemMessage"`
	Specific struct {
		Context string         `json:"additionalContext"`
		Title   string         `json:"sessionTitle"`
		Display string         `json:"displayContent"`
		Input   map[string]any `json:"updatedInput"`
	} `json:"hookSpecificOutput"`
}

func readAnswer(out []byte) (s hookSaid) {
	_ = json.Unmarshal(bytes.TrimSpace(out), &s)
	return s
}

// hook runs the session's hook of event, where it is registered, with Claude
// Code's fields and extra ones. A title in its answer is taken, a systemMessage
// shown (see notice). The caller holds mu.
func (cv *session) hook(event string, extra map[string]any) hookAnswer {
	if cv.session == nil || !cv.session.Hooks || len(cv.session.Command) == 0 {
		return hookAnswer{}
	}
	wd, _ := os.Getwd()
	in := map[string]any{"session_id": cv.localID(), "hook_event_name": event, "cwd": wd}
	if cv.transcript != "" {
		in["transcript_path"] = cv.transcript
	}
	if mode := cv.mode(); mode != "" {
		in["permission_mode"] = mode
	}
	for k, v := range extra {
		in[k] = v
	}
	b, _ := json.Marshal(in)
	cv.arm(event, in, b)
	if !slices.ContainsFunc(cv.hooks, func(h HookOn) bool { return h.Word == "" && h.Rewake == nil && h.takes(event, in) }) {
		return hookAnswer{}
	}
	cmd := exec.Command(cv.session.Command[0], "hook", event)
	cmd.Env = append(os.Environ(), cv.session.Env...)
	cmd.Stdin = bytes.NewReader(b)
	var out bytes.Buffer
	cmd.Stdout = &out
	_ = cmd.Run()
	if cmd.ProcessState == nil {
		return hookAnswer{ran: true, code: -1}
	}
	a := hookAnswer{ran: true, code: cmd.ProcessState.ExitCode()}
	if a.code != 0 {
		return a
	}
	if why := checkHookOutput(event, out.Bytes()); why != "" {
		violation(cv.records, why)
		return a
	}
	said := readAnswer(out.Bytes())
	for _, why := range tooLong(event, said) {
		violation(cv.records, why)
	}
	if said.Specific.Title != "" {
		cv.setTitle(said.Specific.Title)
	}
	if said.Message != "" {
		cv.notice(event, cv.shortened(said.Message))
	}
	a.context, a.display = cv.shortened(said.Specific.Context), said.Specific.Display
	return a
}

// toolsOf is what Claude Code puts before the name of a tool of nestbox's plugin.
const toolsOf = "mcp__plugin_nestbox_nestbox__"

// writeInput gives the lines for the tool process as they reach it once the hooks have
// run that may write a tool's input: updatedInput takes the place of all that the
// session gave, a hook that fails or says nothing leaves it (measured, 2.1.352 and
// 2.1.358). asked is what a question about the last such call shows.
func (cv *session) writeInput(input []byte) (out, asked []byte) {
	lines := bytes.Split(input, []byte("\n"))
	for i, l := range lines {
		var m map[string]any
		if json.Unmarshal(l, &m) != nil || m["method"] != "tools/call" {
			continue
		}
		params, _ := m["params"].(map[string]any)
		name, _ := params["name"].(string)
		in := map[string]any{"session_id": cv.localID(), "hook_event_name": "PreToolUse", "tool_name": toolsOf + name, "tool_input": params["arguments"]}
		for _, h := range cv.hooks {
			if h.Word == "" || h.Rewake != nil || !h.takes("PreToolUse", in) {
				continue
			}
			b, _ := json.Marshal(in)
			said, code := cv.command(b, "hook", h.Word)
			if code != 0 {
				continue
			}
			if why := checkHookOutput("PreToolUse", said); why != "" {
				violation(cv.records, why)
			} else if to := readAnswer(said).Specific.Input; to != nil {
				params["arguments"] = to
			}
			lines[i], _ = json.Marshal(m)
			asked, _ = json.Marshal(params["arguments"])
		}
	}
	return bytes.Join(lines, []byte("\n")), asked
}

// hookTextLimit is how many characters of a hook's additionalContext and of its
// systemMessage Claude Code takes; of a longer one it keeps the whole in a file
// and puts the file's path and a preview in its place (the hooks reference). How
// it counts is not said: here as JavaScript does, which is never fewer. What
// stands between the path and the preview is the stand-in's own.
const (
	hookTextLimit   = 10_000
	hookTextPreview = 2_000
)

// characters is the length of s as JavaScript counts it.
func characters(s string) (n int) {
	for _, r := range s {
		n += max(1, utf16.RuneLen(r))
	}
	return n
}

// tooLong names the texts of a hook's answer that Claude Code would cut.
func tooLong(event string, s hookSaid) (out []string) {
	for _, t := range []struct{ key, text string }{{"additionalContext", s.Specific.Context}, {"systemMessage", s.Message}} {
		if n := characters(t.text); n > hookTextLimit {
			out = append(out, fmt.Sprintf("hook %s: %s has %d characters; above %d it would be cut to a file's path and a preview", event, t.key, n, hookTextLimit))
		}
	}
	return out
}

// shortened is a hook's text as Claude Code goes on with it.
func (cv *session) shortened(text string) string {
	if characters(text) <= hookTextLimit {
		return text
	}
	cv.long++
	name := "hook-output-" + strconv.Itoa(cv.long) + ".txt"
	cv.write(name, text)
	n, end := 0, len(text)
	for i, r := range text {
		if n += max(1, utf16.RuneLen(r)); n > hookTextPreview {
			end = i
			break
		}
	}
	return filepath.Join(cv.dir, name) + "\n" + text[:end]
}

var lineBreak = regexp.MustCompile(`\r\n|\n|\r`)

// notice is what a systemMessage shows (measured, the app and the transcript):
// a folded row, in which each line begins with the name of the hook's event and
// "says: ", a line break of any kind beginning a new line. It is not given to
// Claude and stands in the transcript as an attachment; the rows are appended to
// notices.txt in the session's folder. Of the attachment only its type was seen.
func (cv *session) notice(event, message string) {
	var rows []string
	for _, l := range lineBreak.Split(message, -1) {
		rows = append(rows, event+" says: "+l)
	}
	text := strings.Join(rows, "\n")
	cv.notices++
	if f, err := os.OpenFile(filepath.Join(cv.dir, "notices.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		_, _ = f.WriteString(text + "\n")
		f.Close()
	}
	cv.own(fill("transcript_record/hook_system_message", "text", inString(text), "event", event,
		"uuid", "n"+strconv.Itoa(cv.notices), "time", stamp(), "session", cv.localID(), "version", cv.version))
}
