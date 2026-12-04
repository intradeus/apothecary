package flow

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"apothecary/internal/flow/actionspec"
	"apothecary/internal/flow/agentspec"
	"apothecary/internal/flow/harnessspec"
	"apothecary/internal/flow/signalspec"
)

// Error is a flow validation error pointing at a line in the source file.
type Error struct {
	File string
	Line int
	Msg  string
}

func (e *Error) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s:%d: %s", e.File, e.Line, e.Msg)
	}
	return fmt.Sprintf("%s: %s", e.File, e.Msg)
}

const (
	defaultTimeout       = 30 * time.Minute
	defaultMaxTurns      = 50
	defaultMaxCostUSD    = 10.0
	defaultMaxTotalTurns = 300
)

var slugRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// ReservedRef is the character references use (review#5: attempt 5 of
// review; apothecary/internal/run/ref): no id, port name or path a flow
// defines may hold it, so nothing can pass for a reference. A repo: path is
// exempt — it names a file the repository already has.
const ReservedRef = "#"

// refReserved says why a name or path holding ReservedRef is refused, or "".
func refReserved(what, v string) string {
	if !strings.Contains(v, ReservedRef) {
		return ""
	}
	return fmt.Sprintf("%s %q holds %q, which is reserved for references (review#5 is attempt 5 of review)", what, v, ReservedRef)
}

// notSlug is why an id is not a slug, naming the reservation when that is
// the reason.
func notSlug(id string) string {
	if why := refReserved("id", id); why != "" {
		return why
	}
	return "id is not a slug (lowercase [a-z0-9_-], starting with a letter)"
}

// idPathRe matches a stage id as the parser may produce it: a slug, or a
// sequence path of slugs joined by dots (make.ship.test).
var idPathRe = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)*$`)

// Doc* mirror the YAML schema exactly (unknown fields rejected by the
// strict decoder; pointers distinguish "absent" from explicit zeros). They
// are exported with JSON tags as the graph editor's document model
// (DESIGN3 §2.3): ParseDoc hands the raw shape to the UI, which serializes
// its edits back to YAML.
// DocAsk is the `ask:` section as written.
type DocAsk struct {
	Harness string `yaml:"harness" json:"harness"`
}

type Doc struct {
	Name string `yaml:"name" json:"name"`
	// Version is the grammar the document is written in; it must equal
	// CurrentVersion. Required so a break is a refusal, never a mis-parse.
	Version     int    `yaml:"version" json:"version"`
	Description string `yaml:"description" json:"description,omitempty"`
	// Parameters is the flow's one settings block (FLOWLANG §1): the six the
	// engine reads itself and the flow's own knobs, each with its default.
	Parameters DocParams `yaml:"parameters" json:"parameters,omitempty"`
	// Schemas are the structures the flow's own files hold (FLOWLANG §4),
	// named by the agents' inputs and outputs that read and write them.
	Schemas []DocSchema `yaml:"schemas" json:"schemas,omitempty"`
	// MCPServers are the MCP servers the flow's agents may use (FLOWLANG §1),
	// each agent naming its own in `mcp:`.
	MCPServers []DocMCPServer `yaml:"mcp_servers" json:"mcp_servers,omitempty"`
	// Agents are the agent definitions the flow runs (FLOWLANG §1, v3). A
	// list rather than a mapping so the shape is exactly agentspec.Spec —
	// the same schema the retired library files spoke, with document order
	// preserved for free.
	Agents []agentspec.Spec `yaml:"agents" json:"agents,omitempty"`
	// Sequences are chains of stages written once and run wherever a stage
	// names them (FLOWLANG §1 Sequences); the parser expands every sequence
	// stage in place.
	Sequences []DocSequence `yaml:"sequences" json:"sequences,omitempty"`
	// OperatesOn is what a run of the flow works on (FLOWLANG §1): a ticket,
	// the default, or a merge request someone opened — chosen by whoever
	// starts the run, a person or an automation; nothing the flow listens
	// for starts one.
	OperatesOn string `yaml:"operates_on" json:"operates_on,omitempty"`
	// Ask is the Ask pane (FLOWLANG §1): a read-only session beside the run,
	// on the harness named — a kind, or a $parameter.
	Ask *DocAsk `yaml:"ask" json:"ask,omitempty"`
	// Cache is whether the flow's runs use the project's caches (FLOWLANG
	// §1): true, false or a bool $parameter; absent is true.
	Cache *DocBool `yaml:"cache" json:"cache,omitempty"`
	// Main is the chain that runs when the run starts. Watchers run theirs
	// on each new occurrence of a signal while the run is open; outcomes
	// fire once and end it.
	Main     []DocStage   `yaml:"main" json:"main,omitempty"`
	Watchers []DocWatcher `yaml:"watchers" json:"watchers,omitempty"`
	Outcomes []DocWatcher `yaml:"outcomes" json:"outcomes,omitempty"`
	// Retired keys, read only to point a document at their v5 spelling.
	LegacyStages   yaml.Node `yaml:"stages" json:"-"`
	LegacyPhases   yaml.Node `yaml:"phases" json:"-"`
	LegacyBlocks   yaml.Node `yaml:"blocks" json:"-"`
	LegacyRunStart yaml.Node `yaml:"run_start" json:"-"`
}

// DocSequence is one sequence: a named chain of stages a stage — or a
// watcher, or an outcome — runs with `sequence:`. Nothing opens it; the
// stage that names it runs it in place.
type DocSequence struct {
	ID          string     `yaml:"id" json:"id"`
	Description string     `yaml:"description" json:"description,omitempty"`
	Stages      []DocStage `yaml:"stages" json:"stages"`
}

// DocWatcher is one watcher or one outcome (FLOWLANG §1): the signal it is
// on, and the chain it runs — its own stages, or `sequence:` naming a
// sequence (or `main`, the main chain) to run in place. An outcome's `then:`
// says how the run ends after its chain: done (the default) or abort; an
// outcome with nothing to do but end the run says only that.
type DocWatcher struct {
	ID          string     `yaml:"id" json:"id"`
	Description string     `yaml:"description" json:"description,omitempty"`
	On          DocWait    `yaml:"on" json:"on"`
	Sequence    string     `yaml:"sequence" json:"sequence,omitempty"`
	Stages      []DocStage `yaml:"stages" json:"stages,omitempty"`
	Then        string     `yaml:"then" json:"then,omitempty"`
	// LegacyRun is `run:`, the name sequence: had for a day; read only to
	// say so (run: is a command's script).
	LegacyRun string `yaml:"run" json:"-"`
}

// phaseSrc is one phase as the parser assembles it from the document's
// sections: the main chain, a watcher or an outcome.
type phaseSrc struct {
	id, description string
	kind            PhaseKind
	on              DocWait
	stages          []DocStage
	then            string
	line            int
}

// DocWait is a watcher's or an outcome's `on:` — the wait point that opens
// it: a bare slug (`on: manual`, `on: mr_conflicts`) or a mapping with the
// options.
type DocWait struct {
	Signal   string  `yaml:"signal" json:"signal"`
	Start    string  `yaml:"start" json:"start,omitempty"`
	QuietFor string  `yaml:"quiet_for" json:"quiet_for,omitempty"`
	Max      *DocInt `yaml:"max" json:"max,omitempty"`
}

// UnmarshalYAML accepts the scalar sugar and the mapping form, rejecting
// unknown and repeated keys by hand (a custom unmarshaler bypasses the
// decoder's strictness, as for DocEdge).
func (t *DocWait) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		return n.Decode(&t.Signal)
	case yaml.MappingNode:
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			if seen[k.Value] {
				return fmt.Errorf("line %d: %q set twice", k.Line, k.Value)
			}
			seen[k.Value] = true
			var err error
			switch k.Value {
			case "signal":
				err = v.Decode(&t.Signal)
			case "start":
				err = v.Decode(&t.Start)
			case "quiet_for":
				err = v.Decode(&t.QuietFor)
			case "max":
				t.Max = new(DocInt)
				err = v.Decode(t.Max)
			default:
				return fmt.Errorf("line %d: field %s not found in type flow.DocWait (signal, start, quiet_for, max)", k.Line, k.Value)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("line %d: on must be a slug (manual or a signal) or a mapping {signal, start, quiet_for, max}", n.Line)
}

// DocParams is the document's `parameters:` block: an ordered mapping of
// name to {type, list, default, description, enum} — or, for the six the
// engine reads itself, to a bare default. Order is kept so the editor
// round-trips the author's layout.
type DocParams struct {
	Entries []DocParamEntry
}

// DocParamEntry is one declared parameter, in document order.
type DocParamEntry struct {
	Name  string
	Param DocParam
	Line  int
}

// DocParam is the long form of a parameter declaration: what it holds is
// declared (type, list), never read off its default.
type DocParam struct {
	Type        ParamType     `yaml:"type" json:"type,omitempty"`
	List        bool          `yaml:"list" json:"list,omitempty"`
	Default     DocParamValue `yaml:"default" json:"default"`
	Description string        `yaml:"description" json:"description,omitempty"`
	Enum        []string      `yaml:"enum" json:"enum,omitempty"`
}

// MarshalJSON emits the declaration with its default typed by its type:
// true, 10, 1.5, "text" — or a list of them. A bare known default has no
// type of its own; it is typed by the engine's.
func (d DocParam) MarshalJSON() ([]byte, error) {
	typ := d.Type
	if typ == "" {
		typ = d.Default.Hint
	}
	var def json.RawMessage
	switch {
	case d.Default.IsList:
		def = json.RawMessage(EncodeParamList(typ, d.Default.Items))
	default:
		def = typedJSON(typ, d.Default.Text)
	}
	type wire struct {
		Type        ParamType       `json:"type,omitempty"`
		List        bool            `json:"list,omitempty"`
		Default     json.RawMessage `json:"default"`
		Description string          `json:"description,omitempty"`
		Enum        []string        `json:"enum,omitempty"`
	}
	return json.Marshal(wire{d.Type, d.List, def, d.Description, d.Enum})
}

// typedJSON is one value as JSON: a bool or a number bare when it parses as
// one, anything else a string.
func typedJSON(typ ParamType, text string) json.RawMessage {
	switch typ {
	case ParamBool:
		if _, err := strconv.ParseBool(text); err == nil {
			return json.RawMessage(text)
		}
	case ParamInt, ParamFloat:
		if _, err := strconv.ParseFloat(text, 64); err == nil {
			return json.RawMessage(text)
		}
	}
	b, _ := json.Marshal(text)
	return b
}

// DocParamValue is a parameter's default as written: one value (Text) or a
// list of them (Items, IsList). Its declared type says how it reads; Hint is
// what the YAML wrote it as (true → bool, 10 → int, 1.5 → float, else a
// string) — the type a bare known default has, and what a declaration
// missing its type is told to say.
type DocParamValue struct {
	Hint   ParamType
	Text   string
	Items  []string
	IsList bool
	Set    bool
}

func (v *DocParamValue) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		if n.ShortTag() == "!!null" {
			return fmt.Errorf("line %d: a parameter needs a default value", n.Line)
		}
		*v = DocParamValue{Hint: yamlHint(n), Text: n.Value, Set: true}
		return nil
	case yaml.SequenceNode:
		out := DocParamValue{IsList: true, Set: true, Items: []string{}}
		for _, it := range n.Content {
			if it.Kind != yaml.ScalarNode || it.ShortTag() == "!!null" {
				return fmt.Errorf("line %d: a list default holds values — true/false, numbers or strings", it.Line)
			}
			if out.Hint == "" {
				out.Hint = yamlHint(it)
			}
			out.Items = append(out.Items, it.Value)
		}
		if out.Hint == "" {
			out.Hint = ParamString
		}
		*v = out
		return nil
	}
	return fmt.Errorf("line %d: a parameter's default is a value, or a list of values", n.Line)
}

// yamlHint is the type a YAML scalar is written as.
func yamlHint(n *yaml.Node) ParamType {
	switch n.ShortTag() {
	case "!!bool":
		return ParamBool
	case "!!int":
		return ParamInt
	case "!!float":
		return ParamFloat
	}
	return ParamString
}

func (v *DocParamValue) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var x any
	if err := dec.Decode(&x); err != nil {
		return err
	}
	one := func(x any) (ParamType, string, error) {
		switch t := x.(type) {
		case bool:
			return ParamBool, strconv.FormatBool(t), nil
		case json.Number:
			if _, err := t.Int64(); err == nil {
				return ParamInt, t.String(), nil
			}
			return ParamFloat, t.String(), nil
		case string:
			return ParamString, t, nil
		}
		return "", "", fmt.Errorf("a parameter default is true/false, a number, a string, or a list of them")
	}
	if list, ok := x.([]any); ok {
		out := DocParamValue{IsList: true, Set: true, Items: []string{}}
		for _, it := range list {
			h, text, err := one(it)
			if err != nil {
				return err
			}
			if out.Hint == "" {
				out.Hint = h
			}
			out.Items = append(out.Items, text)
		}
		if out.Hint == "" {
			out.Hint = ParamString
		}
		*v = out
		return nil
	}
	h, text, err := one(x)
	if err != nil {
		return err
	}
	*v = DocParamValue{Hint: h, Text: text, Set: true}
	return nil
}

// UnmarshalYAML reads the ordered mapping, both forms, rejecting repeated
// names and unknown keys by hand (a custom unmarshaler bypasses the
// decoder's strictness, as for DocIO).
func (d *DocParams) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode && n.Tag == "!!null" {
		return nil
	}
	if n.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: parameters must be a mapping of name: {type, default, description, enum}", n.Line)
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if seen[k.Value] {
			return fmt.Errorf("line %d: parameter %q declared twice", k.Line, k.Value)
		}
		seen[k.Value] = true
		e := DocParamEntry{Name: k.Value, Line: k.Line}
		switch v.Kind {
		case yaml.ScalarNode:
			if err := e.Param.Default.UnmarshalYAML(v); err != nil {
				return err
			}
		case yaml.MappingNode:
			keys := map[string]bool{}
			for j := 0; j+1 < len(v.Content); j += 2 {
				kk, vv := v.Content[j], v.Content[j+1]
				if keys[kk.Value] {
					return fmt.Errorf("line %d: %q set twice", kk.Line, kk.Value)
				}
				keys[kk.Value] = true
				var err error
				switch kk.Value {
				case "type":
					err = vv.Decode(&e.Param.Type)
				case "list":
					err = vv.Decode(&e.Param.List)
				case "default":
					err = e.Param.Default.UnmarshalYAML(vv)
				case "description":
					err = vv.Decode(&e.Param.Description)
				case "enum":
					err = vv.Decode(&e.Param.Enum)
				default:
					return fmt.Errorf("line %d: field %s not found in type flow.DocParam (type, list, default, description, enum)", kk.Line, kk.Value)
				}
				if err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("line %d: parameter %q must be a mapping {type, default, description, enum} (a bare default is for the engine's own: %s)", v.Line, k.Value, strings.Join(KnownParamOrder, ", "))
		}
		d.Entries = append(d.Entries, e)
	}
	return nil
}

// MarshalJSON emits the block as an ordered object of long forms, one shape
// for the editor whatever the author wrote.
func (d DocParams) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, e := range d.Entries {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(e.Name)
		if err != nil {
			return nil, err
		}
		val, err := json.Marshal(e.Param)
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(val)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// UnmarshalJSON reads either form back, keeping key order.
func (d *DocParams) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	// The token walk below stops at the last member without reading the
	// closing brace, so a truncated object would pass it: check the syntax
	// first, with the error json.Unmarshal gives.
	if !json.Valid(trimmed) {
		var v any
		return json.Unmarshal(trimmed, &v)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return fmt.Errorf("parameters: expected a JSON object")
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, ok := keyTok.(string)
		if !ok {
			return fmt.Errorf("parameters: expected a string key")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		e := DocParamEntry{Name: key}
		if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] == '{' {
			if err := json.Unmarshal(t, &e.Param); err != nil {
				return err
			}
		} else if err := e.Param.Default.UnmarshalJSON(t); err != nil {
			return err
		}
		d.Entries = append(d.Entries, e)
	}
	return nil
}

// DocInt is an integer field that may read a parameter instead:
// `max_turns: 25` or `max_turns: $turns`.
type DocInt struct {
	Int int
	Ref string // "$name" when the field reads a parameter
}

func (d *DocInt) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: expected an integer or a $parameter", n.Line)
	}
	switch n.ShortTag() {
	case "!!int":
		i, err := strconv.Atoi(n.Value)
		if err != nil {
			return fmt.Errorf("line %d: %q is not an integer", n.Line, n.Value)
		}
		d.Int = i
	case "!!str":
		if !strings.HasPrefix(n.Value, "$") {
			return fmt.Errorf("line %d: %q is not an integer or a $parameter", n.Line, n.Value)
		}
		d.Ref = n.Value
	default:
		return fmt.Errorf("line %d: %q is not an integer or a $parameter", n.Line, n.Value)
	}
	return nil
}

// MarshalJSON emits the number, or the "$name" string when the field reads
// a parameter.
func (d DocInt) MarshalJSON() ([]byte, error) {
	if d.Ref != "" {
		return json.Marshal(d.Ref)
	}
	return json.Marshal(d.Int)
}

func (d *DocInt) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var x any
	if err := dec.Decode(&x); err != nil {
		return err
	}
	switch t := x.(type) {
	case json.Number:
		i, err := t.Int64()
		if err != nil {
			return fmt.Errorf("%s is not an integer", t)
		}
		d.Int = int(i)
	case string:
		if !strings.HasPrefix(t, "$") {
			return fmt.Errorf("%q is not an integer or a $parameter", t)
		}
		d.Ref = t
	default:
		return fmt.Errorf("expected an integer or a $parameter")
	}
	return nil
}

// DocBool is a bool field that may read a parameter instead:
// `start_held: true` or `start_held: $collab`.
type DocBool struct {
	Bool bool
	Ref  string // "$name" when the field reads a parameter
}

func (d *DocBool) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("line %d: expected true, false or a $parameter", n.Line)
	}
	switch n.ShortTag() {
	case "!!bool":
		b, err := strconv.ParseBool(n.Value)
		if err != nil {
			return fmt.Errorf("line %d: %q is not true or false", n.Line, n.Value)
		}
		d.Bool = b
	case "!!str":
		if !strings.HasPrefix(n.Value, "$") {
			return fmt.Errorf("line %d: %q is not true, false or a $parameter", n.Line, n.Value)
		}
		d.Ref = n.Value
	default:
		return fmt.Errorf("line %d: %q is not true, false or a $parameter", n.Line, n.Value)
	}
	return nil
}

// MarshalYAML emits the bool, or the "$name" scalar when the field reads a
// parameter: the scalar UnmarshalYAML reads back.
func (d DocBool) MarshalYAML() (any, error) {
	if d.Ref != "" {
		return d.Ref, nil
	}
	return d.Bool, nil
}

// MarshalJSON emits the bool, or the "$name" string when the field reads a
// parameter.
func (d DocBool) MarshalJSON() ([]byte, error) {
	if d.Ref != "" {
		return json.Marshal(d.Ref)
	}
	return json.Marshal(d.Bool)
}

func (d *DocBool) UnmarshalJSON(data []byte) error {
	var x any
	if err := json.Unmarshal(data, &x); err != nil {
		return err
	}
	switch t := x.(type) {
	case bool:
		d.Bool = t
	case string:
		if !strings.HasPrefix(t, "$") {
			return fmt.Errorf("%q is not true, false or a $parameter", t)
		}
		d.Ref = t
	default:
		return fmt.Errorf("expected true, false or a $parameter")
	}
	return nil
}

type DocStage struct {
	ID string `yaml:"id" json:"id"`
	// Sequence names a sequence this stage runs in its place (FLOWLANG §1
	// Sequences): a sequence stage, which has no type.
	Sequence    string `yaml:"sequence" json:"sequence,omitempty"`
	Type        string `yaml:"type" json:"type,omitempty"`
	Description string `yaml:"description" json:"description,omitempty"`
	RunIf       string `yaml:"run_if" json:"run_if,omitempty"`
	Agent       string `yaml:"agent" json:"agent,omitempty"`
	Model       string `yaml:"model" json:"model,omitempty"`
	Harness     string `yaml:"harness" json:"harness,omitempty"`
	// HarnessOptions are settings only one harness understands, by harness
	// kind (harnessspec): only the block of the kind the stage runs on applies.
	HarnessOptions map[string]map[string]string `yaml:"harness_options" json:"harness_options,omitempty"`
	MaxTurns       *DocInt                      `yaml:"max_turns" json:"max_turns,omitempty"`
	Timeout        string                       `yaml:"timeout" json:"timeout,omitempty"`
	Input          *DocPorts                    `yaml:"input" json:"input,omitempty"`
	Output         *DocPorts                    `yaml:"output" json:"output,omitempty"`
	With           *DocIO                       `yaml:"with" json:"with,omitempty"`
	Run            string                       `yaml:"run" json:"run,omitempty"`
	RunRef         string                       `yaml:"run_ref" json:"run_ref,omitempty"`
	EachRepo       bool                         `yaml:"each_repo" json:"each_repo,omitempty"`
	// ReuseSession is a pointer because it is on unless a stage says false.
	ReuseSession *bool `yaml:"reuse_session" json:"reuse_session,omitempty"`
	// StartHeld opens every attempt in the run owner's hands (FLOWLANG §2
	// agent).
	StartHeld *DocBool `yaml:"start_held" json:"start_held,omitempty"`
	Question  string   `yaml:"question" json:"question,omitempty"`
	Action    string   `yaml:"action" json:"action,omitempty"`
	Service   string   `yaml:"service" json:"service,omitempty"`
	Do        string   `yaml:"do" json:"do,omitempty"`
	For       string   `yaml:"for" json:"for,omitempty"`
	OnSuccess string   `yaml:"on_success" json:"on_success,omitempty"`
	OnFail    *DocEdge `yaml:"on_fail" json:"on_fail,omitempty"`
	OnReject  *DocEdge `yaml:"on_reject" json:"on_reject,omitempty"`
	OnTimeout *DocEdge `yaml:"on_timeout" json:"on_timeout,omitempty"`

	// Retired fields, still decoded so the parser can answer with the
	// upgrade (FLOWLANG §7) instead of the strict decoder's bare "field not
	// found". They carry json:"-": the editor never sees or round-trips them.
	Verdict bool   `yaml:"verdict" json:"-"`
	Ping    string `yaml:"ping" json:"-"`
	Payload string `yaml:"payload" json:"-"`
	Body    string `yaml:"body" json:"-"`
	Include string `yaml:"include" json:"-"`
	When    string `yaml:"when" json:"-"`

	// line is the stage's source line; scope the path of sequence stages it
	// was expanded through (empty for a stage written in its chain). Set by
	// the parser, never part of the document.
	line  int
	scope string
}

// retired lists the v1 spellings this stage still carries, each with the
// upgrade to make. Checked before anything else so an old document gets one
// actionable error rather than a cascade of "field does not apply".
func (r *DocStage) retired() []string {
	var msgs []string
	if r.Verdict {
		msgs = append(msgs, `"verdict" is retired: declare a verdict-typed output on the agent (outputs: [{name: verdict, type: verdict}]) and state it on the stage (output: { verdict: { to: artifacts/verdict.json, type: verdict } })`)
	}
	if r.Ping != "" {
		msgs = append(msgs, `"ping" is retired: every human_gate is the same machine now — say what you are asking in "question"`)
	}
	if r.Payload != "" {
		msgs = append(msgs, fmt.Sprintf(`"payload" is retired: a gate shows an input port — from: a path, %s or %s`, SourceMRURL, SourceWorkspace))
	}
	if r.Body != "" {
		msgs = append(msgs, `"body" is retired: use type: action, action: create_mr with input: { body: { from: <path>, type: file } }`)
	}
	if r.Include != "" {
		msgs = append(msgs, fmt.Sprintf(`"include" is retired: a stage runs a sequence with "sequence" (sequence: %s)`, r.Include))
	}
	if r.When != "" {
		msgs = append(msgs, fmt.Sprintf(`"when" is now "run_if" (run_if: %s)`, r.When))
	}
	return msgs
}

// edges maps the declared edge kinds to their raw fields. Adding a kind
// (DESIGN3 §2.1): one DocStage field, one row here, one edgeKinds row, one
// raise site in the engine — parse, validation, routing and the edge_taken
// event generalize.
func (r *DocStage) edges() map[string]*DocEdge {
	return map[string]*DocEdge{EdgeFail: r.OnFail, EdgeReject: r.OnReject, EdgeTimeout: r.OnTimeout}
}

// edgeKindSpec declares one recoverable edge kind: where it may appear. What
// an edge carries is not declared — it follows from the kind (FeedSentinel),
// and the target decides whether to bind it.
type edgeKindSpec struct {
	on []StageType
}

var edgeKinds = map[string]edgeKindSpec{
	// An action fails too when its outcome is wrong in a way a retry or an
	// agent can fix (a merge that conflicts); its infrastructure errors stay
	// terminal. With no on_fail, any failure is terminal.
	EdgeFail: {on: []StageType{StageAgent, StageCommand, StageWait, StageAction, StageService}},
	// A rejection carries its rationale — an agent's verdict comments or a
	// gate's feedback text. Either way the target reads one $DECISION.
	EdgeReject: {on: []StageType{StageAgent, StageHumanGate}},
	// on_timeout routes stage timeouts separately from failures ("stuck ≠
	// broken": retry the same stage fresh vs. go fix the code). When a stage
	// declares no on_timeout, the engine falls back to on_fail.
	EdgeTimeout: {on: []StageType{StageAgent, StageCommand, StageWait, StageService}},
}

type DocEdge struct {
	To   string   `yaml:"to" json:"to"`
	Max  *DocInt  `yaml:"max" json:"max,omitempty"`
	Feed string   `yaml:"feed" json:"feed,omitempty"`
	Then *DocEdge `yaml:"then" json:"then,omitempty"`
}

// UnmarshalYAML accepts the mapping form ({to, max, feed, then}) and, as
// sugar, a bare terminal name — `on_reject: abort` reads exactly like what
// it does. A custom unmarshaler bypasses the decoder's KnownFields
// strictness, so unknown keys are rejected by hand.
func (e *DocEdge) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		return n.Decode(&e.To)
	case yaml.MappingNode:
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			// A custom unmarshaler bypasses yaml.v3's duplicate-key check, so
			// `{to: a, to: b}` would silently keep the last value.
			if seen[k.Value] {
				return fmt.Errorf("line %d: %q set twice", k.Line, k.Value)
			}
			seen[k.Value] = true
			var err error
			switch k.Value {
			case "to":
				err = v.Decode(&e.To)
			case "max":
				e.Max = new(DocInt)
				err = v.Decode(e.Max)
			case "feed":
				err = v.Decode(&e.Feed)
			case "then":
				e.Then = &DocEdge{}
				err = v.Decode(e.Then)
			default:
				return fmt.Errorf("line %d: field %s not found in type flow.DocEdge", k.Line, k.Value)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("line %d: edge must be a mapping, or one of %q, %q, %q, %q, %q", n.Line, TerminalEnd, TerminalDone, TerminalAbort, ReservedDebug, ReservedImpasse)
}

// IOPair is one named literal in an action stage's `with:` — one value, or
// a list of them (Items, IsList) for a list setting. Line is retained for
// error reporting; it is not part of the JSON document shape.
type IOPair struct {
	Name   string
	Value  string
	Items  []string
	IsList bool
	Line   int
}

// DocIO is an action stage's settings (`with:`) in the document model: an
// ordered mapping of name to literal (FLOWLANG §2 action). Pairs preserves
// document order: editor round-trips must stay deterministic, and
// encoding/json would sort a Go map's keys.
type DocIO struct {
	Pairs []IOPair
}

// UnmarshalYAML accepts the mapping form only. A custom unmarshaler bypasses
// the decoder's KnownFields strictness, so duplicate keys and non-scalar
// values are rejected by hand (as DocEdge does).
func (d *DocIO) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.MappingNode:
		pairs, err := decodeYAMLPairs(n)
		if err != nil {
			return err
		}
		d.Pairs = pairs
		return nil
	case yaml.ScalarNode:
		if n.Tag == "!!null" { // `input:` with no value — treat as absent
			return nil
		}
		return fmt.Errorf("line %d: must be a {name: value} mapping, not a bare value — name what %q is for", n.Line, n.Value)
	case yaml.SequenceNode:
		return fmt.Errorf("line %d: must be a {name: value} mapping, not a list — name each entry", n.Line)
	}
	return fmt.Errorf("line %d: must be a {name: value} mapping", n.Line)
}

// MarshalJSON emits the mapping in pair order.
func (d DocIO) MarshalJSON() ([]byte, error) { return marshalOrderedPairs(d.Pairs) }

// UnmarshalJSON reads a JSON object into ordered pairs. Defensive: the server
// does not decode Doc from JSON today, but a symmetric codec keeps round-trip
// tests and any future caller honest.
func (d *DocIO) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	pairs, err := unmarshalOrderedPairs(trimmed)
	d.Pairs = pairs
	return err
}

// decodeYAMLPairs reads an ordered mapping node into IOPairs, rejecting
// duplicate keys and mappings: a value is a literal, or a list of them.
func decodeYAMLPairs(n *yaml.Node) ([]IOPair, error) {
	seen := map[string]bool{}
	var pairs []IOPair
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if seen[k.Value] {
			return nil, fmt.Errorf("line %d: %q given twice", k.Line, k.Value)
		}
		seen[k.Value] = true
		pr := IOPair{Name: k.Value, Value: v.Value, Line: k.Line}
		switch v.Kind {
		case yaml.ScalarNode:
		case yaml.SequenceNode:
			pr.Value, pr.IsList, pr.Items = "", true, []string{}
			for _, it := range v.Content {
				if it.Kind != yaml.ScalarNode {
					return nil, fmt.Errorf("line %d: %q: a list holds literals, not mappings or lists", it.Line, k.Value)
				}
				pr.Items = append(pr.Items, it.Value)
			}
		default:
			return nil, fmt.Errorf("line %d: %q: value must be a literal or a list of them, not a mapping", v.Line, k.Value)
		}
		pairs = append(pairs, pr)
	}
	return pairs, nil
}

// marshalOrderedPairs writes IOPairs as a JSON object preserving order.
func marshalOrderedPairs(pairs []IOPair) ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(p.Name)
		if err != nil {
			return nil, err
		}
		var val []byte
		if p.IsList {
			val, err = json.Marshal(p.Items)
		} else {
			val, err = json.Marshal(p.Value)
		}
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(val)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// unmarshalOrderedPairs walks a JSON object token stream into ordered IOPairs.
func unmarshalOrderedPairs(data []byte) ([]IOPair, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return nil, fmt.Errorf("expected a JSON object")
	}
	var pairs []IOPair
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("expected a string key")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		pr := IOPair{Name: key}
		if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] == '[' {
			pr.IsList, pr.Items = true, []string{}
			if err := json.Unmarshal(t, &pr.Items); err != nil {
				return nil, err
			}
		} else if err := json.Unmarshal(t, &pr.Value); err != nil {
			return nil, err
		}
		pairs = append(pairs, pr)
	}
	return pairs, nil
}

// Load reads, parses and validates a flow file, setting Flow.Hash.
func Load(path string) (*Flow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(filepath.Base(path), data)
}

// Structural limits (FLOWLANG §6, PLAN5 M22). A flow is a hand-written
// control-flow document, so these sit far above anything sane and exist to
// bound what a malicious or generated file can cost the parser and the
// editor rather than to constrain authors.
const (
	maxDocBytes   = 1 << 20 // 1 MiB, matching the HTTP body cap
	maxStages     = 128
	maxAgents     = 64
	maxChainDepth = 8
	// maxSequenceDepth bounds how deep sequences run sequences: a chain's
	// sequence stage expands at most this many levels.
	maxSequenceDepth = 3
	maxParams        = 32 // the flow's own, beyond the engine-known six
)

// Parse parses and validates a flow document with its parameters at their
// defaults. filename is used in errors only.
func Parse(filename string, data []byte) (*Flow, error) { return parseBound(filename, data, nil) }

// ParseBound parses a flow document with parameter values bound — the
// project's, then the run's — in place of the defaults (FLOWLANG §1). The
// same validation runs on the bound values, so a binding that breaks a rule
// is a *Error naming the parameter.
func ParseBound(filename string, data []byte, bindings map[string]string) (*Flow, error) {
	return parseBound(filename, data, bindings)
}

func parseBound(filename string, data []byte, bindings map[string]string) (*Flow, error) {
	p := &parser{file: filename, bindings: bindings, params: map[string]*Param{}, used: map[string]bool{}}

	if len(data) > maxDocBytes {
		return nil, p.errf(1, "flow document is %d bytes; the limit is %d", len(data), maxDocBytes)
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, p.wrapYAML(err)
	}

	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	var raw Doc
	if err := dec.Decode(&raw); err != nil {
		return nil, p.wrapYAML(err)
	}
	// A second document would be silently ignored, so a flow split by `---`
	// would run as only its first half.
	var extra Doc
	if err := dec.Decode(&extra); err == nil {
		return nil, p.errf(1, "a flow file holds one document; everything after the first %q separator would be ignored", "---")
	}

	if len(doc.Content) > 0 {
		p.root = doc.Content[0]
		// Anchors and aliases would let one document expand into another on
		// re-emission, breaking the canonical round-trip the editor relies on
		// and hiding structure from a reader.
		if err := p.rejectAliases(p.root); err != nil {
			return nil, err
		}
	}
	total := len(raw.Main)
	for _, list := range [][]DocWatcher{raw.Watchers, raw.Outcomes} {
		for i := range list {
			total += len(list[i].Stages)
		}
	}
	if total > maxStages {
		return nil, p.errf(p.keyLine("main"), "flow declares %d stages; the limit is %d", total, maxStages)
	}
	if len(raw.Agents) > maxAgents {
		return nil, p.errf(p.keyLine("agents"), "flow declares %d agents; the limit is %d", len(raw.Agents), maxAgents)
	}

	f, err := p.build(&raw)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	f.Hash = hex.EncodeToString(sum[:])
	f.file, f.src = filename, slices.Clone(data)
	if len(bindings) > 0 {
		f.Bindings = maps.Clone(bindings)
	}
	return f, nil
}

// ParseDoc validates the document (full Parse) and returns the raw schema
// shape for the graph editor. The Doc preserves absent-vs-set (pointers,
// empty strings), so the editor round-trips without baking defaults in.
func ParseDoc(filename string, data []byte) (*Doc, error) {
	if _, err := Parse(filename, data); err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	var d Doc
	if err := dec.Decode(&d); err != nil {
		return nil, err
	}
	return &d, nil
}

type parser struct {
	file string
	root *yaml.Node // document mapping node, for line lookups
	// sequences are the declared sequences by id (sequenceOrder in document
	// order); topSequences maps each sequence stage written in a chain to the
	// expanded id of its first stage, the stage a route to it lands on.
	sequences     map[string]*sequenceDef
	sequenceOrder []string
	topSequences  map[string]string
	// stageLines are the source lines of the flattened stages, in order
	// (top-level stages, or every phase's stages one phase after another).
	stageLines []int
	// bindings are the parameter values this parse applies (nil = the
	// defaults); params the declared parameters by name, plist them in
	// document order; used which were read; refs where (for the editor).
	bindings map[string]string
	params   map[string]*Param
	plist    []Param
	used     map[string]bool
	refs     []ParamRef
	// schemas are the flow's structures by name, for the bindings that name
	// one (a command's long form).
	schemas map[string]bool
}

func (p *parser) errf(line int, format string, args ...any) error {
	return &Error{File: p.file, Line: line, Msg: fmt.Sprintf(format, args...)}
}

// wrapYAML prefixes yaml.v3 errors (which already carry "line N:") with the
// filename and strips the library's boilerplate.
func (p *parser) wrapYAML(err error) error {
	msg := err.Error()
	msg = strings.TrimPrefix(msg, "yaml: unmarshal errors:\n  ")
	msg = strings.TrimPrefix(msg, "yaml: ")
	msg = strings.ReplaceAll(msg, "\n  ", "; ")
	// The strict decoder names an unknown key by its Go type: say it the way
	// the document does, with the keys that part of it takes.
	if m := unknownKeyRe.FindStringSubmatch(msg); m != nil {
		line, _ := strconv.Atoi(m[1])
		where, keys := "the document", ""
		if k, ok := keysOf[m[3]]; ok {
			where, keys = k.where, strings.Join(yamlKeysOf(k.typ), ", ")
		}
		if keys != "" {
			keys = " — it takes " + keys
		}
		return &Error{File: p.file, Line: line, Msg: fmt.Sprintf("unknown key %q in %s%s", m[2], where, keys)}
	}
	return &Error{File: p.file, Msg: msg}
}

// unknownKeyRe matches the strict decoder's "line 5: field mian not found in
// type flow.Doc" (and the hand-written decoders' same wording).
var unknownKeyRe = regexp.MustCompile(`^line (\d+): field (\S+) not found in type ([\w.]+)`)

// keysOf names, for each decoded type, the part of the document it is.
var keysOf = map[string]struct {
	where string
	typ   reflect.Type
}{
	"flow.Doc":             {"the document", reflect.TypeOf(Doc{})},
	"flow.DocStage":        {"a stage", reflect.TypeOf(DocStage{})},
	"flow.DocWatcher":      {"a watcher or an outcome", reflect.TypeOf(DocWatcher{})},
	"flow.DocSequence":     {"a sequence", reflect.TypeOf(DocSequence{})},
	"flow.DocWait":         {"on:", reflect.TypeOf(DocWait{})},
	"flow.DocParam":        {"a parameter", reflect.TypeOf(DocParam{})},
	"flow.DocEdge":         {"a route", reflect.TypeOf(DocEdge{})},
	"agentspec.Spec":       {"an agent", reflect.TypeOf(agentspec.Spec{})},
	"agentspec.InputDecl":  {"an agent's input", reflect.TypeOf(agentspec.InputDecl{})},
	"agentspec.OutputDecl": {"an agent's output", reflect.TypeOf(agentspec.OutputDecl{})},
}

// yamlKeysOf lists the YAML keys a struct reads, retired ones (json "-") and
// edges' retired feed aside.
func yamlKeysOf(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		key, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		if key == "" || key == "-" || f.Tag.Get("json") == "-" || (t == reflect.TypeOf(DocEdge{}) && key == "feed") {
			continue
		}
		out = append(out, key)
	}
	return out
}

// rejectAliases refuses YAML anchors/aliases and merge keys anywhere in the
// document (FLOWLANG §6). They are legal YAML but hostile here: the graph
// editor re-emits a canonical form, so an aliased document would not survive
// a round-trip unchanged, and a reader cannot see a stage's real shape.
func (p *parser) rejectAliases(n *yaml.Node) error {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.AliasNode {
		return p.errf(n.Line, "YAML aliases (*name) are not allowed — write the value out")
	}
	if n.Anchor != "" {
		return p.errf(n.Line, "YAML anchors (&%s) are not allowed — write the value out", n.Anchor)
	}
	for _, c := range n.Content {
		if err := p.rejectAliases(c); err != nil {
			return err
		}
	}
	return nil
}

// keyLine returns the line of a top-level key, or 0.
func (p *parser) keyLine(key string) int {
	if p.root == nil || p.root.Kind != yaml.MappingNode {
		return 0
	}
	for i := 0; i+1 < len(p.root.Content); i += 2 {
		if p.root.Content[i].Value == key {
			return p.root.Content[i].Line
		}
	}
	return 0
}

// stageLine returns the line of the i-th (flattened) stage node, or 0.
func (p *parser) stageLine(i int) int {
	if i < len(p.stageLines) {
		return p.stageLines[i]
	}
	return p.seqLine("main", i)
}

// seqNodes returns a top-level sequence's element nodes, or nil.
func (p *parser) seqNodes(key string) []*yaml.Node {
	if p.root == nil || p.root.Kind != yaml.MappingNode {
		return nil
	}
	for k := 0; k+1 < len(p.root.Content); k += 2 {
		if p.root.Content[k].Value == key && p.root.Content[k+1].Kind == yaml.SequenceNode {
			return p.root.Content[k+1].Content
		}
	}
	return nil
}

// phaseStageLines lists the lines of a phase node's stages.
func phaseStageLines(ph *yaml.Node) []int {
	if ph == nil || ph.Kind != yaml.MappingNode {
		return nil
	}
	for k := 0; k+1 < len(ph.Content); k += 2 {
		if ph.Content[k].Value == "stages" && ph.Content[k+1].Kind == yaml.SequenceNode {
			var out []int
			for _, c := range ph.Content[k+1].Content {
				out = append(out, c.Line)
			}
			return out
		}
	}
	return nil
}

// seqLine returns the line of the i-th element of a top-level sequence, or 0.
func (p *parser) seqLine(key string, i int) int {
	if p.root == nil || p.root.Kind != yaml.MappingNode {
		return 0
	}
	for k := 0; k+1 < len(p.root.Content); k += 2 {
		if p.root.Content[k].Value == key {
			seq := p.root.Content[k+1]
			if seq.Kind == yaml.SequenceNode && i < len(seq.Content) {
				return seq.Content[i].Line
			}
		}
	}
	return 0
}

func (p *parser) build(raw *Doc) (*Flow, error) {
	f := &Flow{Name: raw.Name, Description: raw.Description}

	if raw.Name == "" {
		return nil, p.errf(1, "flow name is required")
	}
	if err := notAParam(raw.Description); err != nil {
		return nil, p.errf(p.keyLine("description"), "description: %v", err)
	}
	if !slugRe.MatchString(raw.Name) {
		return nil, p.errf(p.keyLine("name"), "flow name %q is not a slug (lowercase [a-z0-9_-], starting with a letter)", raw.Name)
	}
	// Every document states its grammar, so an unfamiliar one is refused
	// rather than half-understood.
	switch raw.Version {
	case CurrentVersion:
	case 0:
		return nil, p.errf(1, "version is required (this build speaks version %d)", CurrentVersion)
	default:
		hint := ""
		if raw.Version == 4 {
			hint = " — v5 writes the chain a run starts with under `main:`, the phases that react under `watchers:` and those that end the run under `outcomes:`, and says what a run works on with `operates_on:` (FLOWLANG §1)"
		}
		return nil, p.errf(p.keyLine("version"), "unsupported flow version %d (this build speaks version %d)%s", raw.Version, CurrentVersion, hint)
	}
	if raw.LegacyPhases.Kind != 0 {
		return nil, p.errf(p.keyLine("phases"), "phases: is v4 — the chain a run starts with goes under `main:`, the phases that react under `watchers:`, those that end the run under `outcomes:`")
	}
	if raw.LegacyStages.Kind != 0 {
		return nil, p.errf(p.keyLine("stages"), "stages: is v4's shorthand — write the chain under `main:`")
	}
	if raw.LegacyBlocks.Kind != 0 {
		return nil, p.errf(p.keyLine("blocks"), "blocks: is now sequences: — the same list under its new name; a stage runs one with sequence:")
	}
	if raw.LegacyRunStart.Kind != 0 {
		return nil, p.errf(p.keyLine("run_start"), "run_start: is now operates_on: — what a run of the flow works on, %s, %s or %s; whoever starts the run picks which one", OperatesOnTicket, OperatesOnMR, OperatesOnNothing)
	}
	switch raw.OperatesOn {
	case "", OperatesOnTicket:
		f.OperatesOn = OperatesOnTicket
	case OperatesOnMR:
		f.OperatesOn = OperatesOnMR
	case OperatesOnNothing:
		f.OperatesOn = OperatesOnNothing
	default:
		return nil, p.errf(p.keyLine("operates_on"), "operates_on %q must be %s (the default: a run works on a ticket), %s (a run works on a merge request someone opened) or %s (a run is a workspace on a branch, with no ticket or merge request behind it)", raw.OperatesOn, OperatesOnTicket, OperatesOnMR, OperatesOnNothing)
	}

	var err error
	if err = p.buildParameters(f, &raw.Parameters); err != nil {
		return nil, err
	}
	if raw.Ask != nil {
		at := p.keyLine("ask")
		if raw.Ask.Harness == "" {
			return nil, p.errf(at, "ask: harness is required — the harness kind the Ask pane runs on, or a $parameter")
		}
		v, via, err := p.lookup(raw.Ask.Harness, paramSite{field: "ask.harness", typ: ParamString, unbound: true})
		if err != nil {
			return nil, p.errf(at, "ask: harness: %v", err)
		}
		if v != "" && !slugRe.MatchString(v) {
			return nil, p.errf(at, "ask: harness %q%s is not a slug (kind existence is checked at run creation)", v, via)
		}
		f.Ask = &Ask{Harness: v}
	}
	f.Cache = true
	if raw.Cache != nil {
		b, err := p.lookupBool(raw.Cache, paramSite{field: "cache", typ: ParamBool})
		if err != nil {
			return nil, p.errf(p.keyLine("cache"), "cache: %v", err)
		}
		f.Cache = b
	}
	if f.Schemas, err = p.buildSchemas(raw.Schemas); err != nil {
		return nil, err
	}
	p.schemas = map[string]bool{}
	for _, s := range f.Schemas {
		p.schemas[s.Name] = true
	}
	if f.MCPServers, err = p.buildMCPServers(raw.MCPServers); err != nil {
		return nil, err
	}
	if f.Agents, err = p.buildAgents(raw.Agents, f); err != nil {
		return nil, err
	}

	// The document's sections are phases underneath: the main chain, then
	// each watcher, then each outcome, in document order.
	srcs, err := p.phaseSources(raw, f)
	if err != nil {
		return nil, err
	}
	// The main chain is a sequence too, so a watcher can run it again
	// (`sequence: main`): its stages, as written.
	sequences := raw.Sequences
	for i := range sequences {
		if sequences[i].ID == MainPhase {
			return nil, p.errf(p.seqLine("sequences", i), "sequence %q: the name is the flow's main chain (a watcher runs it with `sequence: %s`) — name the sequence otherwise", MainPhase, MainPhase)
		}
	}
	if len(srcs) > 0 && srcs[0].kind == PhaseMain {
		sequences = append(slices.Clone(sequences), DocSequence{ID: MainPhase, Description: "the main chain", Stages: slices.Clone(srcs[0].stages)})
	}
	if err = p.buildSequences(sequences); err != nil {
		return nil, err
	}
	if err = p.indexSequenceStages(srcs); err != nil {
		return nil, err
	}
	var rawStages []DocStage
	if f.Phases, rawStages, err = p.buildPhases(srcs, f); err != nil {
		return nil, err
	}
	ids := map[string]int{} // id -> stage index, for uniqueness + edge targets
	for i := range rawStages {
		s, err := p.buildStage(&rawStages[i], i, f.Defaults)
		if err != nil {
			return nil, err
		}
		if prev, dup := ids[s.ID]; dup {
			return nil, p.errf(s.Line, "stage %q: duplicate id (first declared at line %d) — stage ids are one namespace across phases", s.ID, p.stageLine(prev))
		}
		ids[s.ID] = i
		f.Stages = append(f.Stages, *s)
	}
	for pi := range f.Phases {
		ph := &f.Phases[pi]
		for i := ph.First; i <= ph.Last; i++ {
			f.Stages[i].Phase = ph.ID
		}
	}
	// References made from stages learn their phase now that stages have one.
	for i := range p.refs {
		if r := &p.refs[i]; r.Stage != "" && r.Phase == "" {
			if st := f.Stage(r.Stage); st != nil {
				r.Phase = st.Phase
			}
		}
	}

	// The success chain is explicit in the model (DESIGN3 §2.1); absent
	// on_success is YAML sugar for "next stage in document order", and the
	// last stage of a chain ends the PHASE (end) — the run goes back to
	// waiting — unless nothing could follow: the main chain of a flow with
	// no watcher and no outcome ends the run (done), and an outcome ends it
	// the way its then says (done by default). After this loop every stage
	// has a concrete target.
	watches := len(f.Phases) > 0 && (len(f.Phases) > 1 || !f.Phases[0].IsMain())
	for i := range f.Stages {
		if f.Stages[i].OnSuccess == "" {
			if i == len(f.Stages)-1 || f.Stages[i+1].Phase != f.Stages[i].Phase {
				f.Stages[i].OnSuccess = TerminalEnd
				switch ph := f.Phase(f.Stages[i].Phase); {
				case ph == nil:
				case ph.IsOutcome():
					f.Stages[i].OnSuccess = ph.Then
				case ph.IsMain() && !watches:
					f.Stages[i].OnSuccess = TerminalDone
				}
			} else {
				f.Stages[i].OnSuccess = f.Stages[i+1].ID
			}
		}
	}

	if err := p.validateFlow(f, ids); err != nil {
		return nil, err
	}
	if err := p.validatePhases(f, ids); err != nil {
		return nil, err
	}
	if err := p.validateNothing(f); err != nil {
		return nil, err
	}
	if err := p.deriveParamRoles(f); err != nil {
		return nil, err
	}
	// Contracts are checked here rather than in a second, project-aware pass:
	// v3 flows carry their agents, so a binding that violates one is a parse
	// error like any other (PLAN5 M26).
	warns, err := p.validateContracts(f)
	if err != nil {
		return nil, err
	}
	f.Params, f.Refs = p.plist, p.refs
	warns = append(warns, untemplatedWarnings(f)...)
	for i := range f.Params {
		if pr := &f.Params[i]; !pr.Known && !p.used[pr.Name] {
			warns = append(warns, fmt.Sprintf("parameter %q is declared but nothing reads it ($%s)", pr.Name, pr.Name))
		}
	}
	for _, name := range unusedSchemas(f) {
		warns = append(warns, fmt.Sprintf("schema %q is declared but no input or output names it", name))
	}
	for _, name := range p.unusedSequences(raw.Sequences) {
		warns = append(warns, fmt.Sprintf("sequence %q is never run (nothing checks its stages until something does)", name))
	}
	warns = append(warns, waitWarnings(f)...)
	f.Warnings = warns
	return f, nil
}

// buildParameters reads the flow's one settings block (FLOWLANG §1): the six
// engine-known parameters, validated by the rules their old homes had and
// landing in Defaults and Budget, and the flow's own, typed by their
// defaults. A bound value (p.bindings) replaces the default everywhere a
// value is checked, so a project's binding is validated exactly like the
// author's default.
func (p *parser) buildParameters(f *Flow, raw *DocParams) error {
	line := p.keyLine("parameters")
	errf := func(at int, format string, args ...any) error {
		if at == 0 {
			at = line
		}
		return p.errf(at, "parameters: "+format, args...)
	}
	custom := 0
	for i := range raw.Entries {
		e := &raw.Entries[i]
		if !ParamNameRe.MatchString(e.Name) {
			return errf(e.Line, "%q is not a parameter name (lowercase [a-z0-9_], starting with a letter)", e.Name)
		}
		pr := Param{Name: e.Name, Type: e.Param.Type, List: e.Param.List,
			Description: e.Param.Description, Enum: e.Param.Enum, Line: e.Line}
		// No default: the parameter has no value until a configuration sets it or
		// a run sets it — allowed only where a model, a harness or a ticket
		// status is read, which the site checks (lookup). A default of $name
		// reads another parameter's value instead (checked below, once every
		// one is declared).
		if !e.Param.Default.Set {
			pr.Required = true
		} else if !e.Param.Default.IsList && IsParamRef(e.Param.Default.Text) {
			pr.DefaultRef = e.Param.Default.Text[1:]
		}
		if kt, known := KnownParams[e.Name]; known {
			// The engine's own: their type is the engine's, a bare default
			// is enough, and a declaration may only agree with it.
			pr.Known = true
			if pr.Type != "" && pr.Type != kt {
				return errf(e.Line, "%s is the engine's: a %s, not a %s", e.Name, kt, pr.Type)
			}
			if pr.List || e.Param.Default.IsList {
				return errf(e.Line, "%s is the engine's: one %s, not a list", e.Name, kt)
			}
			if pr.Required && knownDefaults[e.Name] != "" {
				return errf(e.Line, "%s: default is required (omit the entry for the engine's own, %s)", e.Name, knownDefaults[e.Name])
			}
			pr.Type = kt
		} else {
			if custom++; custom > maxParams {
				return errf(e.Line, "declares more than %d parameters of its own", maxParams)
			}
			if pr.Type == "" {
				if pr.Required || pr.DefaultRef != "" {
					return errf(e.Line, "%s: type is required (%s)", e.Name, joinTypes())
				}
				hint := fmt.Sprintf("type: %s", e.Param.Default.Hint)
				if e.Param.Default.IsList {
					hint += ", list: true"
				}
				return errf(e.Line, "%s: type is required — %s (%s)", e.Name, hint, joinTypes())
			}
			if !slices.Contains(ParamTypes, pr.Type) {
				return errf(e.Line, "%s: type %q must be one of %s", e.Name, pr.Type, joinTypes())
			}
			if e.Param.Default.Set && pr.DefaultRef == "" && pr.List != e.Param.Default.IsList {
				if pr.List {
					return errf(e.Line, "%s is a list: its default is a list too (default: [a, b])", e.Name)
				}
				return errf(e.Line, "%s: the default is a list — declare list: true, or give one value", e.Name)
			}
		}
		if len(pr.Enum) > 0 && pr.Type != ParamString {
			return errf(e.Line, "%s: enum applies to a string parameter (this one is %s)", e.Name, pr.Type)
		}
		// The default reads as the declared type, however the YAML spelled it.
		var err error
		if pr.Required || pr.DefaultRef != "" {
			// The value comes from a binding or another parameter: nothing
			// to parse here.
		} else if e.Param.Default.IsList {
			items := make([]string, 0, len(e.Param.Default.Items))
			for _, it := range e.Param.Default.Items {
				v, ierr := parseParamItem(&Param{Name: pr.Name, Type: pr.Type}, it)
				if ierr != nil {
					return errf(e.Line, "%s: default: %v", e.Name, ierr)
				}
				items = append(items, v)
			}
			pr.Default = EncodeParamList(pr.Type, items)
		} else if pr.Default, err = parseParamItem(&Param{Name: pr.Name, Type: pr.Type}, e.Param.Default.Text); err != nil {
			return errf(e.Line, "%s: default: %v", e.Name, err)
		}
		if len(pr.Description) > 500 {
			return errf(e.Line, "%s: description is longer than 500 characters", e.Name)
		}
		if err := notAParam(pr.Description); err != nil {
			return errf(e.Line, "%s: description: %v", e.Name, err)
		}
		if len(pr.Enum) > 0 {
			seen := map[string]bool{}
			for _, v := range pr.Enum {
				if v == "" || seen[v] {
					return errf(e.Line, "%s: enum values must be distinct and non-empty", e.Name)
				}
				seen[v] = true
			}
			var defaults []string
			if !pr.Required && pr.DefaultRef == "" {
				defaults = []string{pr.Default}
				if pr.List {
					defaults, _ = DecodeParamList(pr.Default)
				}
			}
			for _, d := range defaults {
				if !contains(pr.Enum, d) {
					return errf(e.Line, "%s: default %q is not one of its enum (%s)", e.Name, d, strings.Join(pr.Enum, " | "))
				}
			}
		}
		p.plist = append(p.plist, pr)
	}
	// The known ones the document omitted exist all the same, at the
	// engine's defaults — so a project can bind, say, max_cost_usd on a flow
	// that never mentions it. harness and model have no default: they exist
	// unbound, for the stages that read them ($harness, $model) to get their
	// value from the project's binding or the run.
	have := map[string]bool{}
	for _, pr := range p.plist {
		have[pr.Name] = true
	}
	for _, name := range KnownParamOrder {
		if !have[name] {
			p.plist = append(p.plist, Param{Name: name, Type: KnownParams[name], Default: knownDefaults[name], Known: true, Line: line,
				Required: knownDefaults[name] == ""})
		}
	}
	for i := range p.plist {
		p.params[p.plist[i].Name] = &p.plist[i]
	}
	// A default that reads another parameter: declared, of the same type and
	// shape, within this one's enum, and never back to itself. Reading it
	// counts as a use of the other.
	for i := range p.plist {
		pr := &p.plist[i]
		if pr.DefaultRef == "" {
			continue
		}
		seen := map[string]bool{pr.Name: true}
		for name := pr.DefaultRef; ; {
			target := p.params[name]
			if target == nil {
				return errf(pr.Line, "%s: default $%s names no parameter (declared: %s)", pr.Name, name, p.paramNames())
			}
			if target.Type != pr.Type || target.List != pr.List {
				return errf(pr.Line, "%s: default $%s is %s, and this parameter is %s", pr.Name, name, typeWords(target.Type, target.List), typeWords(pr.Type, pr.List))
			}
			if seen[name] {
				return errf(pr.Line, "%s: default $%s loops back to itself", pr.Name, name)
			}
			seen[name] = true
			if len(pr.Enum) > 0 {
				for _, v := range target.Enum {
					if !contains(pr.Enum, v) {
						return errf(pr.Line, "%s: default $%s allows %q, which is not in its enum (%s)", pr.Name, name, v, strings.Join(pr.Enum, " | "))
					}
				}
				if len(target.Enum) == 0 {
					return errf(pr.Line, "%s: default $%s needs an enum within %s to be read here", pr.Name, name, strings.Join(pr.Enum, " | "))
				}
			}
			if target.DefaultRef == "" {
				break
			}
			name = target.DefaultRef
		}
		p.used[pr.DefaultRef] = true
	}
	// Bound values: declared, and of their parameter's type — checked once,
	// here, so a bad binding is one error at the block rather than a
	// surprise at the site that reads it.
	if err := ValidateBindings(p.plist, p.bindings); err != nil {
		return errf(0, "%v", err)
	}
	// The engine-known values, validated by the rules their old homes had —
	// in document order, so the first mistake in the document is the one
	// reported.
	val := func(pr *Param) (string, string) {
		if v, ok := p.bindings[pr.Name]; ok {
			return v, " (bound)"
		}
		v, _ := resolveParamValue(p.plist, p.bindings, pr.Name)
		return v, ""
	}
	var d Defaults
	var b Budget
	for i := range p.plist {
		pr := &p.plist[i]
		if !pr.Known {
			continue
		}
		v, via := val(pr)
		switch pr.Name {
		case "harness":
			// No value yet is fine: a configuration sets it, or the run sets
			// it; Flow.Unbound says so until then.
			if v != "" && !slugRe.MatchString(v) {
				return errf(pr.Line, "harness: %q%s is not a slug (lowercase [a-z0-9_-], starting with a letter)", v, via)
			}
			d.Harness = v
		case "model":
			if v != "" && !validModel(v) {
				return errf(pr.Line, "model: %q%s is not of the form provider/model", v, via)
			}
			d.Model = v
		case "timeout":
			t, err := time.ParseDuration(v)
			if err != nil || t <= 0 {
				return errf(pr.Line, "timeout: invalid duration %q%s", v, via)
			}
			d.Timeout = t
		case "max_turns":
			if d.MaxTurns, _ = strconv.Atoi(v); d.MaxTurns <= 0 {
				return errf(pr.Line, "max_turns must be > 0, got %s%s", v, via)
			}
		case "max_cost_usd":
			if b.MaxCostUSD, _ = strconv.ParseFloat(v, 64); b.MaxCostUSD <= 0 {
				return errf(pr.Line, "max_cost_usd must be > 0, got %s%s", v, via)
			}
		case "max_total_turns":
			if b.MaxTotalTurns, _ = strconv.Atoi(v); b.MaxTotalTurns <= 0 {
				return errf(pr.Line, "max_total_turns must be > 0, got %s%s", v, via)
			}
		}
	}
	f.Defaults, f.Budget = d, b
	return nil
}

func joinTypes() string {
	out := make([]string, len(ParamTypes))
	for i, t := range ParamTypes {
		out[i] = string(t)
	}
	return strings.Join(out, " | ")
}

// knownDefaults are the engine-known parameters' values when a document
// omits them (harness and model have none: the stages that read them get a
// value from the project's binding or the run).
var knownDefaults = map[string]string{
	"timeout":         "30m",
	"max_turns":       strconv.Itoa(defaultMaxTurns),
	"max_cost_usd":    strconv.FormatFloat(defaultMaxCostUSD, 'f', -1, 64),
	"max_total_turns": strconv.Itoa(defaultMaxTotalTurns),
}

// paramSite is one place a $parameter may be read: what to record on the
// reference and which type the site takes (an enum site also says which
// values an enum parameter must stay within).
type paramSite struct {
	phase, stage, field, input string
	typ                        ParamType
	values                     []string
	// list: the site takes a list of typ (a list setting); every other
	// takes one value.
	list bool
	// unbound: the site may read a parameter with no value yet (a model, a
	// harness, a ticket status — Flow.Unbound reports it; run creation
	// refuses until bound). Every other site needs the value now.
	unbound bool
}

// lookup resolves a field's raw text: a literal is returned as is; a
// $parameter must be declared and of the site's type (an enum site needs an
// enum within its values), is recorded, and yields the bound value or the
// parameter's default. via names the parameter for error messages, "" for a
// literal.
func (p *parser) lookup(raw string, site paramSite) (value, via string, err error) {
	if !strings.HasPrefix(raw, "$") {
		return raw, "", nil
	}
	if !IsParamRef(raw) {
		if retiredSentinelRe.MatchString(raw) {
			return "", "", fmt.Errorf("%s is not a parameter — parameters are $lowercase names declared under parameters", raw)
		}
		return "", "", fmt.Errorf("%q is not a parameter reference (parameters are $lowercase_name)", raw)
	}
	name := raw[1:]
	pr := p.params[name]
	if pr == nil {
		return "", "", fmt.Errorf("parameter %q is not declared (declared: %s)", name, p.paramNames())
	}
	if pr.Type != site.typ || pr.List != site.list {
		return "", "", fmt.Errorf("parameter %q is %s, and this field takes %s", name, typeWords(pr.Type, pr.List), typeWords(site.typ, site.list))
	}
	if site.values != nil {
		if len(pr.Enum) == 0 {
			return "", "", fmt.Errorf("parameter %q needs an enum within %s to be read here", name, strings.Join(site.values, " | "))
		}
		for _, v := range pr.Enum {
			if !slices.Contains(site.values, v) {
				return "", "", fmt.Errorf("parameter %q allows %q, which this field does not (%s)", name, v, strings.Join(site.values, " | "))
			}
		}
	}
	p.used[name] = true
	p.refs = append(p.refs, ParamRef{Param: name, Phase: site.phase, Stage: site.stage, Field: site.field, Input: site.input})
	via = fmt.Sprintf(" (parameter %q)", name)
	v, ok := resolveParamValue(p.plist, p.bindings, name)
	if !ok && !site.unbound {
		return "", "", fmt.Errorf("parameter %q has no value: give it a default, or bind it — only a model, a harness or a ticket status may wait for one", name)
	}
	return v, via, nil
}

// listSetting resolves a list setting: a YAML list of literals, or a list
// $parameter of strings. Each item must say something; an empty list is
// none.
func (p *parser) listSetting(stage string, pr IOPair) ([]string, error) {
	items, via := pr.Items, ""
	if !pr.IsList {
		if !strings.HasPrefix(pr.Value, "$") {
			return nil, fmt.Errorf("a list: %s: [%s] — or a list $parameter", pr.Name, pr.Value)
		}
		v, by, err := p.lookup(pr.Value, paramSite{stage: stage, field: "with", input: pr.Name, typ: ParamString, list: true})
		if err != nil {
			return nil, err
		}
		if items, err = DecodeParamList(v); err != nil {
			return nil, fmt.Errorf("%q%s is not a list", v, by)
		}
		via = by
	}
	for _, it := range items {
		if strings.TrimSpace(it) == "" || strings.HasPrefix(it, "$") {
			return nil, fmt.Errorf("item %q%s must be a literal that says something", it, via)
		}
	}
	return items, nil
}

// typeWords says what a parameter or a site holds: "a string", "a list of
// strings".
func typeWords(t ParamType, list bool) string {
	if list {
		return "a list of " + string(t) + "s"
	}
	return "a " + string(t)
}

// lookupInt resolves an integer field: the literal, or an int parameter.
func (p *parser) lookupInt(raw *DocInt, site paramSite) (int, string, error) {
	if raw.Ref == "" {
		return raw.Int, "", nil
	}
	v, via, err := p.lookup(raw.Ref, site)
	if err != nil {
		return 0, "", err
	}
	n, _ := strconv.Atoi(v) // the parameter's type guarantees it parses
	return n, via, nil
}

// lookupBool resolves a bool field: the literal, or a bool parameter.
func (p *parser) lookupBool(raw *DocBool, site paramSite) (bool, error) {
	if raw.Ref == "" {
		return raw.Bool, nil
	}
	v, _, err := p.lookup(raw.Ref, site)
	if err != nil {
		return false, err
	}
	b, _ := strconv.ParseBool(v) // the parameter's type guarantees it parses
	return b, nil
}

// lookupDuration resolves a duration field: the literal, or a duration
// parameter; either must parse as a positive duration.
func (p *parser) lookupDuration(raw string, site paramSite) (time.Duration, string, error) {
	v, via, err := p.lookup(raw, site)
	if err != nil {
		return 0, "", err
	}
	t, err := time.ParseDuration(v)
	if err != nil || t <= 0 {
		return 0, via, fmt.Errorf("invalid %s %q%s", site.field, v, via)
	}
	return t, via, nil
}

// buildRunIf parses a stage condition: a run fact by its path, the ticket's
// change type compared with a value, or a bool parameter — which folds right
// here, so the engine never sees it.
func (p *parser) buildRunIf(raw string, site paramSite) (*Cond, error) {
	if l, r, neq := cutCompare(raw); l != "" {
		if l != CondChangeType {
			return nil, fmt.Errorf("%q is not a condition: only %s compares (== or !=), with one of %s",
				raw, CondChangeType, strings.Join(CondChangeTypes, ", "))
		}
		if !slices.Contains(CondChangeTypes, r) {
			return nil, fmt.Errorf("%q is not a condition: %q is not a change type (%s)",
				raw, r, strings.Join(CondChangeTypes, ", "))
		}
		return &Cond{Fact: l, Value: r, Not: neq}, nil
	}
	// Negation is spelled `not x`: a leading `!` would be a YAML tag.
	term, not := strings.CutPrefix(raw, "not ")
	term = strings.TrimSpace(term)
	switch {
	case term == CondTracker || term == CondSubject:
		return &Cond{Fact: term, Not: not}, nil
	case term == CondChangeType:
		return nil, fmt.Errorf("%q is not a condition: %s compares, as `%s == fix` or `%s != chore`",
			raw, CondChangeType, CondChangeType, CondChangeType)
	case strings.HasPrefix(term, "$"):
		v, _, err := p.lookup(term, site)
		if err != nil {
			return nil, err
		}
		b, _ := strconv.ParseBool(v) // the parameter's type guarantees it parses
		if b != not {
			return nil, nil // holds: no condition to carry
		}
		return &Cond{Fact: CondNever}, nil
	}
	return nil, fmt.Errorf("%q is not a condition: %s, %s or a $bool parameter, each optionally negated as `not x`, or %s == (or !=) one of %s",
		raw, CondTracker, CondSubject, CondChangeType, strings.Join(CondChangeTypes, ", "))
}

// cutCompare splits `left == right` or `left != right`, trimmed; left is ""
// when raw is no comparison. `not` does not combine with one: `!=` says it.
func cutCompare(raw string) (left, right string, neq bool) {
	for _, op := range []string{"!=", "=="} {
		if l, r, ok := strings.Cut(raw, op); ok {
			l = strings.TrimSpace(l)
			if l == "" {
				l = op // never a fact: the caller reports the whole of raw
			}
			return l, strings.TrimSpace(r), op == "!="
		}
	}
	return "", "", false
}

func (p *parser) paramNames() string {
	names := make([]string, 0, len(p.plist))
	for _, pr := range p.plist {
		names = append(names, pr.Name)
	}
	return strings.Join(names, ", ")
}

// buildAgents validates the document's agent definitions (FLOWLANG §1, v3).
// Since the flow now carries them, every contract check that used to need a
// per-project library is a parse-time fact.
func (p *parser) buildAgents(raw []agentspec.Spec, f *Flow) ([]agentspec.Spec, error) {
	line := p.keyLine("agents")
	seen := map[string]int{}
	for i := range raw {
		sp := &raw[i]
		at := p.seqLine("agents", i)
		if at == 0 {
			at = line
		}
		if sp.Name == "" {
			return nil, p.errf(at, "agent #%d: name is required", i+1)
		}
		if err := agentFreeText(sp); err != nil {
			return nil, p.errf(at, "agent %q: %v", sp.Name, err)
		}
		if err := agentspec.Validate(sp); err != nil {
			return nil, p.errf(at, "agent %q: %v", sp.Name, err)
		}
		if err := agentSchemas(sp, f); err != nil {
			return nil, p.errf(at, "agent %q: %v", sp.Name, err)
		}
		if err := agentMCP(sp, f); err != nil {
			return nil, p.errf(at, "agent %q: %v", sp.Name, err)
		}
		if prev, dup := seen[sp.Name]; dup {
			return nil, p.errf(at, "agent %q: declared twice (first at line %d)", sp.Name, prev)
		}
		if f.Ask != nil && sp.Name == AskAgent {
			return nil, p.errf(at, "agent %q: the name is the Ask pane's (ask:) — call the agent something else", sp.Name)
		}
		seen[sp.Name] = at
	}
	return raw, nil
}

// agentSchemas checks that every schema an agent's inputs and outputs name is
// one the flow declares.
func agentSchemas(sp *agentspec.Spec, f *Flow) error {
	unknown := func(name string) error {
		names := make([]string, 0, len(f.Schemas))
		for _, s := range f.Schemas {
			names = append(names, s.Name)
		}
		declared := "none"
		if len(names) > 0 {
			declared = strings.Join(names, ", ")
		}
		return fmt.Errorf("schema %q is not declared in this flow (add it to the %q block; declared: %s)", name, "schemas", declared)
	}
	for _, in := range sp.Inputs {
		if in.Schema != "" && f.Schema(in.Schema) == nil {
			return fmt.Errorf("input %q: %w", in.Name, unknown(in.Schema))
		}
	}
	for _, out := range sp.Outputs {
		if out.Schema != "" && f.Schema(out.Schema) == nil {
			return fmt.Errorf("output %q: %w", out.Name, unknown(out.Schema))
		}
	}
	return nil
}

// agentFreeText refuses a $parameter as an agent's text — its description,
// prompt, an input's or an output's description, an output's path: an agent
// is pinned as written, and nothing in it is read from the parameters.
func agentFreeText(sp *agentspec.Spec) error {
	check := func(field, v string) error {
		if err := notAParam(v); err != nil {
			return fmt.Errorf("%s: %v", field, err)
		}
		return nil
	}
	if err := check("description", sp.Description); err != nil {
		return err
	}
	if err := check("prompt", sp.Prompt); err != nil {
		return err
	}
	for _, in := range sp.Inputs {
		if err := check(fmt.Sprintf("input %q: description", in.Name), in.Description); err != nil {
			return err
		}
	}
	for _, out := range sp.Outputs {
		if err := check(fmt.Sprintf("output %q: description", out.Name), out.Description); err != nil {
			return err
		}
	}
	return nil
}

func (p *parser) buildStage(raw *DocStage, idx int, d Defaults) (*Stage, error) {
	line := p.stageLine(idx)
	fail := func(format string, args ...any) (*Stage, error) {
		id := raw.ID
		if id == "" {
			id = fmt.Sprintf("#%d", idx+1)
		}
		return nil, p.errf(line, "stage %q: %s", id, fmt.Sprintf(format, args...))
	}

	// A sequence's stage was checked under its own id; its expanded one (a
	// dotted path) is the parser's.
	if msg := idProblem(raw.ID); msg != "" && raw.scope == "" {
		return fail("%s", msg)
	}
	// Retired spellings first: one actionable upgrade beats a cascade of
	// "field does not apply to type" from a document written against v1.
	if msgs := raw.retired(); len(msgs) > 0 {
		return fail("%s", msgs[0])
	}
	st := StageType(raw.Type)
	switch st {
	case StageAgent, StageCommand, StageHumanGate, StageAction, StageWait, StageService, StageManual:
	case "":
		return fail("type is required")
	default:
		return fail("unknown type %q (%s|%s|%s|%s|%s|%s|%s)", raw.Type,
			StageAgent, StageCommand, StageHumanGate, StageAction, StageWait, StageService, StageManual)
	}
	// Reject fields that don't apply to the stage type (DESIGN.md §3: "model
	// only on agent stages"; generalized to every type-specific field).
	type fieldSet struct {
		name string
		set  bool
		on   []StageType
	}
	fields := []fieldSet{
		{"agent", raw.Agent != "", []StageType{StageAgent}},
		{"model", raw.Model != "", []StageType{StageAgent}},
		{"harness", raw.Harness != "", []StageType{StageAgent}},
		{"harness_options", len(raw.HarnessOptions) > 0, []StageType{StageAgent}},
		{"max_turns", raw.MaxTurns != nil, []StageType{StageAgent}},
		// A wait stage may bound how long it waits; absent, it waits forever
		// (like a gate — both park on something outside the run). A command
		// bounds its script.
		{"timeout", raw.Timeout != "", []StageType{StageAgent, StageCommand, StageWait, StageService}},
		{"input", raw.Input != nil, []StageType{StageAgent, StageCommand, StageHumanGate, StageAction, StageManual}},
		{"output", raw.Output != nil, []StageType{StageAgent, StageCommand, StageAction}},
		{"with", raw.With != nil, []StageType{StageAction}},
		{"run", raw.Run != "", []StageType{StageCommand}},
		{"run_ref", raw.RunRef != "", []StageType{StageCommand}},
		{"each_repo", raw.EachRepo, []StageType{StageCommand}},
		{"reuse_session", raw.ReuseSession != nil, []StageType{StageAgent}},
		{"start_held", raw.StartHeld != nil, []StageType{StageAgent}},
		{"question", raw.Question != "", []StageType{StageHumanGate, StageManual}},
		{"action", raw.Action != "", []StageType{StageAction}},
		{"for", raw.For != "", []StageType{StageWait}},
		{"service", raw.Service != "", []StageType{StageService}},
		{"do", raw.Do != "", []StageType{StageService}},
	}
	for kind, re := range raw.edges() {
		fields = append(fields, fieldSet{kind, re != nil, edgeKinds[kind].on})
	}
	for _, fs := range fields {
		if fs.set && !containsType(fs.on, st) {
			return fail("field %q does not apply to type %s (allowed on: %s)", fs.name, st, typeList(fs.on))
		}
	}

	for _, ft := range []struct{ name, v string }{{"description", raw.Description}, {"question", raw.Question}, {"run", raw.Run}} {
		if err := notAParam(ft.v); err != nil {
			if ft.name == "run" {
				return fail("run: %v — a command reads a parameter with run_ref", err)
			}
			return fail("%s: %v", ft.name, err)
		}
	}
	s := &Stage{ID: raw.ID, Type: st, Line: line, Description: raw.Description, Sequence: raw.scope}
	// Ports: what each one says by itself. Whether they fit the agent's or
	// the action's contract, and who writes each path, is validateContracts'
	// once the whole flow is built.
	var perr error
	if s.Inputs, perr = p.buildPorts(raw.Input, portIn, st, raw.ID); perr != nil {
		return fail("%v", perr)
	}
	if s.Outputs, perr = p.buildPorts(raw.Output, portOut, st, raw.ID); perr != nil {
		return fail("%v", perr)
	}
	// site describes a field of this stage that may read a $parameter.
	site := func(field string, typ ParamType, values []string) paramSite {
		return paramSite{stage: raw.ID, field: field, typ: typ, values: values}
	}

	switch st {
	case StageAgent:
		if raw.Agent == "" {
			return fail("agent is required (a name in the flow's agents block)")
		}
		if !slugRe.MatchString(raw.Agent) {
			return fail("agent %q is not a slug", raw.Agent)
		}
		s.Agent = raw.Agent
		s.MaxTurns, s.Timeout = d.MaxTurns, d.Timeout
		s.FreshSession = raw.ReuseSession != nil && !*raw.ReuseSession
		// Harness and model are the stage's to state — a kind or a
		// provider/model, or the parameter it reads ($harness, $model): no
		// stage runs on something the document does not say (FLOWLANG §2).
		// The parameter may have no value yet; the field is then "" until
		// the project or the run gives one (Flow.Unbound).
		if raw.Harness == "" {
			return fail("harness is required — a harness kind, or a $parameter such as $harness")
		}
		hs := site("harness", ParamString, nil)
		hs.unbound = true
		if v, via, err := p.lookup(raw.Harness, hs); err != nil {
			return fail("harness: %v", err)
		} else if v != "" && !slugRe.MatchString(v) {
			return fail("harness %q%s is not a slug (kind existence is checked at run creation)", v, via)
		} else {
			s.Harness = v
		}
		if raw.Model == "" {
			return fail("model is required — provider/model, or a $parameter such as $model")
		}
		ms := site("model", ParamString, nil)
		ms.unbound = true
		if v, via, err := p.lookup(raw.Model, ms); err != nil {
			return fail("model: %v", err)
		} else if v != "" && !validModel(v) {
			return fail("model: %q%s is not of the form provider/model", v, via)
		} else {
			s.Model = v
		}
		if s.HarnessOptions, perr = p.buildHarnessOptions(raw, s.Harness); perr != nil {
			return fail("%v", perr)
		}
		if raw.MaxTurns != nil {
			n, via, err := p.lookupInt(raw.MaxTurns, site("max_turns", ParamInt, nil))
			if err != nil {
				return fail("max_turns: %v", err)
			}
			if n <= 0 {
				return fail("max_turns must be > 0, got %d%s", n, via)
			}
			s.MaxTurns = n
		}
		if raw.StartHeld != nil {
			b, err := p.lookupBool(raw.StartHeld, site("start_held", ParamBool, nil))
			if err != nil {
				return fail("start_held: %v", err)
			}
			s.StartHeld = b
		}
		if raw.Timeout != "" {
			t, _, err := p.lookupDuration(raw.Timeout, site("timeout", ParamDuration, nil))
			if err != nil {
				return fail("%v", err)
			}
			s.Timeout = t
		}
	case StageCommand:
		if (raw.Run != "") == (raw.RunRef != "") {
			return fail("exactly one of run / run_ref is required")
		}
		s.Run, s.EachRepo = raw.Run, raw.EachRepo
		if raw.RunRef != "" {
			v, via, err := p.lookup(raw.RunRef, site("run_ref", ParamString, nil))
			if err != nil {
				return fail("run_ref: %v", err)
			}
			if !slugRe.MatchString(v) {
				return fail("run_ref %q%s is not a slug (key into project.commands)", v, via)
			}
			s.RunRef = v
		}
		if raw.Timeout != "" {
			t, _, err := p.lookupDuration(raw.Timeout, site("timeout", ParamDuration, nil))
			if err != nil {
				return fail("%v", err)
			}
			s.Timeout = t
		}
	case StageHumanGate:
		s.Question = raw.Question
		// A gate shows the human what to review — files, folders of them —
		// and at most one link to open (the merge request, a preview).
		links := 0
		for _, in := range s.Inputs {
			if SourceType(in.Value) != "" {
				links++
			}
		}
		if links > 1 {
			return fail("input: a human_gate opens at most one link; got %d", links)
		}
	case StageManual:
		// Every input — links included — is rendered into the person's brief.
		s.Question = raw.Question

	case StageAction:
		if raw.Action == "" {
			return fail("action is required (%s)", actionspec.Slugs())
		}
		act := actionspec.Get(raw.Action)
		if act == nil {
			return fail("unknown action %q (%s)", raw.Action, actionspec.Slugs())
		}
		s.Action = raw.Action
		given := map[string]bool{}
		for _, pr := range s.Inputs {
			given[pr.Name] = true
		}
		if raw.With != nil {
			for _, pr := range raw.With.Pairs {
				if act.Slug == actionspec.TicketTransition && pr.Name == "status" {
					return fail(`with "status" is retired: to names the tracker's status itself (to: %s), or a string parameter a configuration sets (to: $done_status)`, pr.Value)
				}
				sig := act.Setting(pr.Name)
				if sig == nil {
					if act.Input(pr.Name) != nil {
						return fail("with %q: %q is a file the action reads — a port: input: { %s: { from: …, type: %s } }", pr.Name, pr.Name, pr.Name, act.Input(pr.Name).Type)
					}
					return fail("with %q is not a setting of action %q (settings: %s)", pr.Name, act.Slug, actionspec.Names(act.Settings))
				}
				if sig.Kind == actionspec.KindList {
					items, err := p.listSetting(raw.ID, pr)
					if err != nil {
						return fail("with %q: %v", pr.Name, err)
					}
					given[pr.Name] = true
					s.Settings = append(s.Settings, Setting{Name: pr.Name, Values: items})
					continue
				}
				if pr.IsList {
					return fail("with %q takes one value, not a list (%s)", pr.Name, sig.Description)
				}
				var values []string
				if sig.Kind == actionspec.KindEnum {
					values = sig.Values
				}
				v, via, err := p.lookup(pr.Value, paramSite{stage: raw.ID, field: "with", input: pr.Name, typ: ParamString, values: values, unbound: sig.Unbound})
				if err != nil {
					return fail("with %q: %v", pr.Name, err)
				}
				if sig.Kind == actionspec.KindEnum && !slices.Contains(sig.Values, v) {
					return fail("with %q: %q%s is not one of %s", pr.Name, v, via, strings.Join(sig.Values, " | "))
				}
				// A text setting is the tracker's vocabulary, not ours: only
				// blankness is checkable here — and not while the parameter it
				// reads waits for a value (Flow.Unbound reports that).
				waiting := false
				if via != "" {
					_, bound := resolveParamValue(p.plist, p.bindings, pr.Value[1:])
					waiting = !bound
				}
				if sig.Kind == actionspec.KindText && !waiting && strings.TrimSpace(v) == "" {
					return fail("with %q: a value is required%s (%s)", pr.Name, via, sig.Description)
				}
				given[pr.Name] = true
				s.Settings = append(s.Settings, Setting{Name: pr.Name, Value: v})
			}
		}
		// The action's whole contract is known here: apothecary owns the
		// registry, so unlike an agent's it is checked as the stage is read.
		if err := actionPorts(act, s); err != nil {
			return fail("%v", err)
		}
		for i := range act.Settings {
			if sig := &act.Settings[i]; sig.Required && !given[sig.Name] {
				return fail("action %q requires with %q (%s)", act.Slug, sig.Name, sig.Description)
			}
		}
		// An action may take a value from a file OR from the flow — exactly
		// one, the way a command takes run OR run_ref.
		if group := act.ExactlyOne; len(group) > 0 {
			n := 0
			for _, name := range group {
				if given[name] {
					n++
				}
			}
			if n != 1 {
				return fail("action %q takes exactly one of %s", act.Slug, strings.Join(group, " / "))
			}
		}

	case StageWait:
		if raw.For == "" {
			return fail("for is required (%s)", observedSlugs())
		}
		switch sig := signalspec.Get(raw.For); {
		case sig == nil:
			return fail("unknown signal %q (%s)", raw.For, observedSlugs())
		case !sig.Observed():
			return fail("for: %q is not something the engine observes (%s)", raw.For, observedSlugs())
		}
		// A wait stage is a wait point mid-chain: it parks the phase until
		// the signal holds, then continues.
		w := Wait{Signal: raw.For, Start: StartAuto, Max: 1}
		if raw.Timeout != "" {
			t, _, err := p.lookupDuration(raw.Timeout, site("timeout", ParamDuration, nil))
			if err != nil {
				return fail("%v", err)
			}
			w.Timeout, s.Timeout = t, t
		}
		s.WaitFor, s.Wait = raw.For, &w

	case StageService:
		if raw.Service == "" {
			return fail("service is required: a service the project declares — usually a parameter (service: $app)")
		}
		v, via, err := p.lookup(raw.Service, site("service", ParamString, nil))
		if err != nil {
			return fail("service: %v", err)
		}
		if !slugRe.MatchString(v) {
			return fail("service %q%s is not a slug (a name in the project's services; checked at run creation)", v, via)
		}
		s.Service = v
		s.Do = ServiceStart
		if raw.Do != "" {
			if !slices.Contains(ServiceDos, raw.Do) {
				return fail("do %q must be %s", raw.Do, strings.Join(ServiceDos, " | "))
			}
			s.Do = raw.Do
		}
		if raw.Timeout != "" {
			if s.Do == ServiceStop {
				return fail("timeout bounds how long a start takes to be healthy; a stop has none")
			}
			t, _, err := p.lookupDuration(raw.Timeout, site("timeout", ParamDuration, nil))
			if err != nil {
				return fail("%v", err)
			}
			s.Timeout = t
		}
	}

	// run_if: a condition on any stage type.
	if raw.RunIf != "" {
		w, err := p.buildRunIf(raw.RunIf, site("run_if", ParamBool, nil))
		if err != nil {
			return fail("run_if: %v", err)
		}
		s.RunIf = w
	}

	if raw.OnSuccess == ReservedDebug {
		return fail("on_success cannot be %q — only an edge (on_fail/on_reject/on_timeout) parks for a human", ReservedDebug)
	}
	if raw.OnSuccess == ReservedImpasse {
		return fail("on_success cannot be %q — only an on_reject chain parks for a person's decision", ReservedImpasse)
	}
	if raw.OnSuccess != "" && !routeTerminal(raw.OnSuccess) && !idPathRe.MatchString(raw.OnSuccess) {
		return fail("on_success %q must be a stage id, %q (the phase ends), %q (the run is done) or %q (the run is abandoned)", raw.OnSuccess, TerminalEnd, TerminalDone, TerminalAbort)
	}
	s.OnSuccess = raw.OnSuccess

	s.Edges = map[string]*Edge{}
	for kind, re := range raw.edges() {
		e, err := p.buildEdge(re, kind, s, line)
		if err != nil {
			return nil, err
		}
		if e != nil {
			s.Edges[kind] = e
		}
	}
	// Note: an agent stage's on_reject needs no stage-level flag. Whether the
	// agent renders a verdict is a property of its contract (a verdict-typed
	// output), which the document itself now declares — validateContracts
	// refuses the edge when the agent can never produce one.
	return s, nil
}

// buildHarnessOptions resolves an agent stage's harness_options: every block
// is checked against the registry (harnessspec) and its $parameters recorded,
// so a block for a kind the stage does not resolve to today still keeps its
// parameters used; only the block of harness — the kind the stage runs on —
// is kept. nil when nothing applies.
func (p *parser) buildHarnessOptions(raw *DocStage, harness string) (map[string]string, error) {
	var kept map[string]string
	for _, kind := range slices.Sorted(maps.Keys(raw.HarnessOptions)) {
		h := harnessspec.Get(kind)
		if h == nil {
			return nil, fmt.Errorf("harness_options: harness %q takes no options (harnesses with options: %s)", kind, harnessspec.Kinds())
		}
		if !IsParamRef(raw.Harness) && kind != raw.Harness {
			return nil, fmt.Errorf("harness_options.%s: the stage runs on harness %s, so these options never apply", kind, raw.Harness)
		}
		block := raw.HarnessOptions[kind]
		for _, name := range slices.Sorted(maps.Keys(block)) {
			value := block[name]
			sig := h.Option(name)
			if sig == nil {
				return nil, fmt.Errorf("harness_options.%s: %q is not an option of %s (options: %s)", kind, name, kind, h.Names())
			}
			if strings.TrimSpace(value) == "" {
				return nil, fmt.Errorf("harness_options.%s.%s: a value is required — %s", kind, name, sig.Description)
			}
			if sig.Needs != "" {
				if _, ok := block[sig.Needs]; !ok {
					return nil, fmt.Errorf("harness_options.%s.%s needs %s in the same block", kind, name, sig.Needs)
				}
			}
			var values []string
			if sig.Kind == harnessspec.KindEnum {
				values = sig.Values
			}
			v, via, err := p.lookup(value, paramSite{stage: raw.ID, field: "harness_options", input: kind + "." + name, typ: ParamString, values: values, unbound: sig.Kind == harnessspec.KindModel})
			if err != nil {
				return nil, fmt.Errorf("harness_options.%s.%s: %v", kind, name, err)
			}
			switch sig.Kind {
			case harnessspec.KindModel:
				if v != "" && !validModel(v) {
					return nil, fmt.Errorf("harness_options.%s.%s: %q%s is not of the form provider/model", kind, name, v, via)
				}
				// A model option never means "off": a parameter that
				// resolves must name a model.
				if v == "" && IsParamRef(value) {
					if _, ok := resolveParamValue(p.plist, p.bindings, value[1:]); ok {
						return nil, fmt.Errorf("harness_options.%s.%s: %s is empty — bind a model", kind, name, value)
					}
				}
			case harnessspec.KindEnum:
				if !slices.Contains(sig.Values, v) {
					return nil, fmt.Errorf("harness_options.%s.%s: %q%s is not one of %s", kind, name, v, via, strings.Join(sig.Values, " | "))
				}
			}
			if kind == harness && v != "" {
				if kept == nil {
					kept = map[string]string{}
				}
				kept[name] = v
			}
		}
	}
	return kept, nil
}

// paramFields names where a $parameter is read (FLOWLANG §1 Parameters).
const paramFields = "a stage's model, harness, harness_options, max_turns, timeout, run_ref and run_if, an agent stage's start_held, an action's settings (with), a service stage's service, a run.service.$name source, an edge's max, and a watcher's or an outcome's start, quiet_for and max"

// notAParam refuses a $parameter in a field that reads none: written there,
// $name would stay the text "$name" — never the parameter's value.
func notAParam(v string) error {
	if IsParamRef(strings.TrimSpace(v)) {
		return fmt.Errorf("%s is a parameter, and this field reads none — it would stay the text %q (parameters are read in %s)", strings.TrimSpace(v), strings.TrimSpace(v), paramFields)
	}
	return nil
}

func (p *parser) buildEdge(raw *DocEdge, kind string, s *Stage, line int) (*Edge, error) {
	return p.buildEdgeLink(raw, kind, s, line, 0)
}

// buildEdgeLink validates one link of an edge chain (depth 0 = the edge
// itself, deeper = its then fallbacks).
func (p *parser) buildEdgeLink(raw *DocEdge, kind string, s *Stage, line, depth int) (*Edge, error) {
	if raw == nil {
		return nil, nil
	}
	at := kind
	if depth > 0 {
		at = fmt.Sprintf("%s (then #%d)", kind, depth)
	}
	fail := func(format string, args ...any) (*Edge, error) {
		return nil, p.errf(line, "stage %q: %s: %s", s.ID, at, fmt.Sprintf(format, args...))
	}
	if depth > maxChainDepth {
		return fail("then chain is deeper than %d links", maxChainDepth)
	}
	if raw.Feed != "" {
		// An edge no longer says what it carries: its kind decides that, and
		// the TARGET stage binds the content as an input.
		where := fmt.Sprintf("on stage %q", raw.To)
		if routeTerminal(raw.To) || raw.To == "" {
			where = "on the target stage"
		}
		return fail("%q is retired: read %s from an input port %s instead", "feed", FeedSource(kind), where)
	}
	if raw.To == "" {
		return fail("to is required")
	}
	if raw.To == TerminalEnd || raw.To == TerminalDone {
		// Ending the phase from an edge — a "best effort" stage whose failure
		// is not worth routing anywhere — or the run itself. Like abort,
		// nothing follows.
		what := "the phase ends"
		if raw.To == TerminalDone {
			what = "the run is done"
		}
		switch {
		case raw.Max != nil:
			return fail("max does not apply when to is %q (%s)", raw.To, what)
		case raw.Then != nil:
			return fail("then does not apply when to is %q (nothing runs after: %s)", raw.To, what)
		}
		return &Edge{To: raw.To}, nil
	}
	if raw.To == TerminalAbort {
		// The deliberate stop: taken on first arrival, has no fallback.
		// Anything else on the link is a contradiction.
		switch {
		case raw.Max != nil:
			return fail("max does not apply when to is %q (abort is immediate)", TerminalAbort)
		case raw.Then != nil:
			return fail("then does not apply when to is %q (nothing runs after abort)", TerminalAbort)
		}
		return &Edge{To: TerminalAbort}, nil
	}
	if raw.To == ReservedDebug {
		// The debug leaf: the run parks for a human and comes back to this
		// stage when they continue. Unlimited by nature (bounded by human
		// attention), and nothing can follow it but the stage itself.
		switch {
		case raw.Max != nil:
			return fail("max does not apply when to is %q (the human decides when to stop)", ReservedDebug)
		case raw.Then != nil:
			return fail("then does not apply when to is %q (continuing re-enters this stage; nothing else follows)", ReservedDebug)
		}
		return &Edge{To: ReservedDebug}, nil
	}
	if raw.To == ReservedImpasse {
		// The impasse: rejections ran out, and a person decides — keep
		// going, skip the stage, or give up. Only a rejection reaches it (a
		// failure has the debug leaf), and like the debug leaf it is
		// unlimited and nothing follows it.
		switch {
		case kind != EdgeReject:
			return fail("%q is reached only from on_reject — a rejection is a verdict a person can overrule; a failure goes to %q", ReservedImpasse, ReservedDebug)
		case raw.Max != nil:
			return fail("max does not apply when to is %q (the person decides when to stop)", ReservedImpasse)
		case raw.Then != nil:
			return fail("then does not apply when to is %q (the person's answer says what follows)", ReservedImpasse)
		}
		return &Edge{To: ReservedImpasse}, nil
	}
	if raw.Max == nil {
		return fail("max is required")
	}
	field := edgeMaxField(kind, depth)
	n, via, err := p.lookupInt(raw.Max, paramSite{stage: s.ID, field: field, typ: ParamInt})
	if err != nil {
		return fail("max: %v", err)
	}
	if n == UnlimitedMax {
		// Unlimited links never exhaust, so a fallback after one is dead
		// weight; the human_gate-target rule is cross-stage (validateFlow).
		if raw.Then != nil {
			return fail("then after an unlimited link (max -1%s) is unreachable — it never exhausts", via)
		}
	} else if n < 1 {
		return fail("max must be >= 1 (or -1 for unlimited, with a person on the link), got %d%s", n, via)
	}
	e := &Edge{To: raw.To, Max: n}
	if e.Then, err = p.buildEdgeLink(raw.Then, kind, s, line, depth+1); err != nil {
		return nil, err
	}
	return e, nil
}

// edgeMaxField names an edge link's max as a parameter site: the edge's
// kind, one .then per fallback depth, then .max — on_reject.max,
// on_timeout.then.max.
func edgeMaxField(kind string, depth int) string {
	return kind + strings.Repeat(".then", depth) + ".max"
}

// edgeMaxVia names the parameter an edge link's max was read from, for an
// error found once the flow is built; "" for a literal.
func (p *parser) edgeMaxVia(stage, kind string, depth int) string {
	field := edgeMaxField(kind, depth)
	for _, r := range p.refs {
		if r.Stage == stage && r.Field == field {
			return fmt.Sprintf(" (parameter %q)", r.Param)
		}
	}
	return ""
}

// validateFlow holds the cross-stage rules (DESIGN3 §2.1: explicit graph).
// validateNothing holds a flow whose runs are started on nothing
// (operates_on: nothing) to what such a run has: no ticket. Reading one,
// branching on one or writing to its tracker could never do anything, so
// each is refused where it is written rather than skipped at every run.
func (p *parser) validateNothing(f *Flow) error {
	if !f.OperatesOnNothing() {
		return nil
	}
	const why = "this flow's runs are started on nothing (operates_on: nothing), so they have no ticket"
	for i := range f.Stages {
		s := &f.Stages[i]
		for _, in := range s.Inputs {
			if in.Value == SourceTicket || in.Value == SourceTicketComments {
				return p.errf(s.Line, "stage %q: input %q reads %s, but %s", s.ID, in.Name, in.Value, why)
			}
		}
		if c := s.RunIf; c != nil && (c.Fact == CondTracker || c.Fact == CondChangeType) {
			return p.errf(s.Line, "stage %q: run_if reads %s, but %s", s.ID, c.Fact, why)
		}
		if s.Type == StageAction {
			if act := actionspec.Get(s.Action); act != nil && act.Requires == actionspec.RequiresTracker {
				return p.errf(s.Line, "stage %q: action %s writes to the ticket's tracker, but %s", s.ID, s.Action, why)
			}
		}
	}
	return nil
}

func (p *parser) validateFlow(f *Flow, ids map[string]int) error {
	// Actions marked Single may appear once per phase (a phase run opens one
	// merge request).
	singleAt := map[string]int{} // action|phase -> line
	for i := range f.Stages {
		s := &f.Stages[i]
		for kind, e := range s.Edges {
			for link, depth := e, 0; link != nil; link, depth = link.Then, depth+1 {
				if routeTerminal(link.To) {
					continue
				}
				if _, ok := ids[link.To]; !ok {
					return p.errf(s.Line, "stage %q: %s target %q does not exist", s.ID, kind, link.To)
				}
				if link.Max == UnlimitedMax {
					// Unlimited needs a human on the link: gate target (each
					// firing parks on a decision) or gate source (the link
					// only fires when a human rejects).
					if tgt := &f.Stages[ids[link.To]]; tgt.Type != StageHumanGate && tgt.Type != StageManual && s.Type != StageHumanGate {
						return p.errf(s.Line, "stage %q: %s: max -1%s (unlimited) requires a human on the link: a human_gate source or target, or a manual target — every firing must cost a human decision; budgets cannot bound cost-free retries (use a finite max)",
							s.ID, kind, p.edgeMaxVia(s.ID, kind, depth))
					}
				}
			}
		}
		if !routeTerminal(s.OnSuccess) {
			if _, ok := ids[s.OnSuccess]; !ok {
				return p.errf(s.Line, "stage %q: on_success target %q does not exist", s.ID, s.OnSuccess)
			}
		}
		if s.Type == StageAction {
			if act := actionspec.Get(s.Action); act != nil && act.Single {
				key := s.Action + "|" + s.Phase
				if prev, dup := singleAt[key]; dup {
					return p.errf(s.Line, "stage %q: at most one %q action is allowed per phase (first at line %d)", s.ID, s.Action, prev)
				}
				singleAt[key] = s.Line
			}
		}

	}

	// Success-DAG rule: every stage's on_success chain must reach an end (end
	// or done). A success-only cycle through command stages would consume no
	// turns and no cost — no budget would ever bound it; loops belong to
	// edge kinds carrying max (on_fail/on_reject).
	for i := range f.Stages {
		seen := map[string]bool{}
		cur := &f.Stages[i]
		var path []string
		for {
			if seen[cur.ID] {
				return p.errf(f.Stages[i].Line, "success cycle: %s -> %s — the on_success chain must reach %q or %q (use on_fail/on_reject for loops; they carry max)",
					strings.Join(path, " -> "), cur.ID, TerminalEnd, TerminalDone)
			}
			seen[cur.ID] = true
			path = append(path, cur.ID)
			if routeTerminal(cur.OnSuccess) {
				break
			}
			cur = &f.Stages[ids[cur.OnSuccess]]
		}
	}

	// Reachability: every stage reachable from its phase's first stage via
	// on_success or any edge — an orphaned stage would never execute.
	reached := map[string]bool{}
	var queue []string
	for _, ph := range f.Phases {
		if ph.First <= ph.Last { // an outcome may have no chain
			queue = append(queue, f.Stages[ph.First].ID)
		}
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if reached[id] {
			continue
		}
		reached[id] = true
		s := &f.Stages[ids[id]]
		if !routeTerminal(s.OnSuccess) {
			queue = append(queue, s.OnSuccess)
		}
		for _, e := range s.Edges {
			for link := e; link != nil; link = link.Then {
				if !routeTerminal(link.To) {
					queue = append(queue, link.To)
				}
			}
		}
	}
	for i := range f.Stages {
		if !reached[f.Stages[i].ID] {
			first := f.Stages[i].ID
			if ph := f.Phase(f.Stages[i].Phase); ph != nil {
				first = f.Stages[ph.First].ID
			}
			return p.errf(f.Stages[i].Line, "stage %q is unreachable from the first stage of its phase (%q)", f.Stages[i].ID, first)
		}
	}
	return nil
}

// phaseSources assembles the document's sections into phases: the main
// chain (MainPhase, run when the run starts), then each watcher, then each
// outcome. A watcher's or an outcome's `sequence: X` is a chain of one
// sequence stage running X, named after the watcher. Every stage remembers
// its line before sequences are expanded, which copies stages out of where
// they were written.
func (p *parser) phaseSources(raw *Doc, f *Flow) ([]phaseSrc, error) {
	var out []phaseSrc
	switch {
	case len(raw.Main) > 0:
		main := phaseSrc{id: MainPhase, kind: PhaseMain, line: p.keyLine("main"),
			stages: slices.Clone(raw.Main)}
		for j := range main.stages {
			main.stages[j].line = p.seqLine("main", j)
		}
		out = append(out, main)
	case !f.OperatesOnMR():
		return nil, p.errf(p.keyLine("main"), "main is required: the chain a run starts with (only a flow whose runs are started on a merge request may leave it out, and only watch it)")
	case len(raw.Watchers) == 0:
		return nil, p.errf(p.keyLine("watchers"), "a flow with no main chain does its work in watchers: declare at least one")
	}
	for _, sec := range []struct {
		key  string
		kind PhaseKind
		list []DocWatcher
	}{{"watchers", PhaseWatcher, raw.Watchers}, {"outcomes", PhaseOutcome, raw.Outcomes}} {
		nodes := p.seqNodes(sec.key)
		for i := range sec.list {
			w := &sec.list[i]
			ps := phaseSrc{id: w.ID, description: w.Description, kind: sec.kind, on: w.On, then: w.Then, line: p.seqLine(sec.key, i)}
			switch {
			case w.LegacyRun != "":
				return nil, p.errf(ps.line, "%s %q: run: is retired here — a %s runs a sequence with sequence: %s (run is a command's script)", sec.kind, w.ID, sec.kind, w.LegacyRun)
			case w.Sequence != "" && len(w.Stages) > 0:
				return nil, p.errf(ps.line, "%s %q: sequence or stages, not both — sequence names a chain to run in place, stages are the %s's own", sec.kind, w.ID, sec.kind)
			case w.Sequence != "":
				ps.stages = []DocStage{{ID: w.ID, Sequence: w.Sequence, line: ps.line}}
			default:
				ps.stages = slices.Clone(w.Stages)
				var lines []int
				if i < len(nodes) {
					lines = phaseStageLines(nodes[i])
				}
				for j := range ps.stages {
					ps.stages[j].line = ps.line
					if j < len(lines) {
						ps.stages[j].line = lines[j]
					}
				}
			}
			out = append(out, ps)
		}
	}
	return out, nil
}

// buildPhases turns the phase sources into phases and their stages, every
// sequence written out. Watcher and outcome ids are one namespace.
func (p *parser) buildPhases(srcs []phaseSrc, f *Flow) ([]Phase, []DocStage, error) {
	var phases []Phase
	var stages []DocStage
	seen := map[string]int{}
	p.stageLines = nil
	for i := range srcs {
		rp := &srcs[i]
		line := rp.line
		fail := func(format string, args ...any) ([]Phase, []DocStage, error) {
			if rp.kind == PhaseMain {
				return nil, nil, p.errf(line, "main: %s", fmt.Sprintf(format, args...))
			}
			id := rp.id
			if id == "" {
				id = fmt.Sprintf("#%d", i+1)
			}
			return nil, nil, p.errf(line, "%s %q: %s", rp.kind, id, fmt.Sprintf(format, args...))
		}
		var on Wait
		switch rp.kind {
		case PhaseMain:
			// Nothing opens it: it runs when someone — a person or an
			// automation — starts the run.
			on = Wait{Start: StartManual, Max: UnlimitedMax}
		default:
			switch {
			case rp.id == "":
				return fail("id is required")
			case !slugRe.MatchString(rp.id):
				return fail("%s", notSlug(rp.id))
			case rp.id == MainPhase:
				return fail("id %q is the main chain's", MainPhase)
			}
			if err := notAParam(rp.description); err != nil {
				return fail("description: %v", err)
			}
			if prev, dup := seen[rp.id]; dup {
				return fail("duplicate id (first declared at line %d) — watchers and outcomes are one namespace", prev)
			}
			seen[rp.id] = line
			var err error
			if on, err = p.buildWait(&rp.on, rp.id, rp.kind); err != nil {
				return fail("on: %v", err)
			}
		}
		switch rp.kind {
		case PhaseWatcher:
			if rp.then != "" {
				return fail("then is an outcome's — a watcher's chain ends with %q and the run goes back to waiting", TerminalEnd)
			}
			if len(rp.stages) == 0 {
				return fail("a watcher needs a chain: stages, or sequence: a sequence (or %s) to run in place", MainPhase)
			}
		case PhaseOutcome:
			if rp.then != "" && rp.then != TerminalDone && rp.then != TerminalAbort {
				return fail("then %q must be %s (the run completes) or %s (the run is abandoned)", rp.then, TerminalDone, TerminalAbort)
			}
			if len(rp.stages) == 0 && rp.then == "" {
				return fail("an outcome needs a chain or `then: %s` / `then: %s` — what ends the run", TerminalDone, TerminalAbort)
			}
		}
		// The phase's stages with every sequence written out.
		own, err := p.expand(rp.stages, &expandScope{})
		if err != nil {
			return nil, nil, err
		}
		if len(stages)+len(own) > maxStages {
			return fail("the flow expands to more than %d stages (sequences written out)", maxStages)
		}
		then := rp.then
		if rp.kind == PhaseOutcome && then == "" {
			then = TerminalDone
		}
		ph := Phase{ID: rp.id, Description: rp.description, Kind: rp.kind, On: on, Then: then,
			BringsMR: rp.kind == PhaseMain && f.OperatesOnMR(), First: len(stages), Last: len(stages) + len(own) - 1, Line: line}
		phases = append(phases, ph)
		stages = append(stages, own...)
		for j := range own {
			p.stageLines = append(p.stageLines, own[j].line)
		}
	}
	return phases, stages, nil
}

// buildWait validates a watcher's or an outcome's opening wait point on its
// own (FLOWLANG §1): what it opens on and the options that apply to it.
// Whether the flow can satisfy it (a merge request to watch) is a warning,
// not a rule.
func (p *parser) buildWait(raw *DocWait, phaseID string, kind PhaseKind) (Wait, error) {
	w := Wait{Signal: raw.Signal, Start: StartManual, Max: UnlimitedMax}
	site := func(field string, typ ParamType, values []string) paramSite {
		return paramSite{phase: phaseID, field: field, typ: typ, values: values}
	}
	opens := observedSlugs()
	if kind == PhaseWatcher {
		opens = signalspec.Manual + " (a person starts it from the run page), or " + opens
	}
	if w.Signal == "" {
		return w, fmt.Errorf("signal is required: %s", opens)
	}
	sig := signalspec.Get(w.Signal)
	if sig == nil {
		return w, fmt.Errorf("unknown signal %q (%s)", w.Signal, opens)
	}
	switch {
	case kind == PhaseOutcome && !sig.Observed():
		return w, fmt.Errorf("an outcome fires on something the engine observes (%s): a person ends a run with Abort", observedSlugs())
	}
	fires := sig.Observed()
	// The policy: only a signal the engine observes has one. For manual a
	// person's act is the start.
	if raw.Start != "" {
		if !fires {
			return w, fmt.Errorf("start does not apply to %q — nothing fires to decide about: a person's act is the start", w.Signal)
		}
		v, via, err := p.lookup(raw.Start, site("start", ParamString, []string{string(StartAuto), string(StartConfirm), string(StartManual)}))
		if err != nil {
			return w, fmt.Errorf("start: %v", err)
		}
		switch Start(v) {
		case StartAuto, StartConfirm, StartManual:
			w.Start = Start(v)
		default:
			return w, fmt.Errorf("start %q%s must be %s, %s or %s", v, via, StartAuto, StartConfirm, StartManual)
		}
	} else if fires {
		w.Start = StartAuto
	}
	if raw.QuietFor != "" {
		if !sig.Debounced {
			return w, fmt.Errorf("quiet_for applies only to a signal that fires on activity (%s does not)", w.Signal)
		}
		v, via, err := p.lookup(raw.QuietFor, site("quiet_for", ParamDuration, nil))
		if err != nil {
			return w, fmt.Errorf("quiet_for: %v", err)
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			return w, fmt.Errorf("quiet_for: invalid duration %q%s", v, via)
		}
		if d < time.Minute {
			return w, fmt.Errorf("quiet_for must be at least 1m, got %s%s", v, via)
		}
		w.QuietFor = d
	}
	// Runs per subject are unbounded unless the flow caps them: a watcher
	// runs as often as its signal brings a NEW fact (an occurrence key
	// never fires twice), and the run's budget bounds what that may cost.
	if raw.Max != nil {
		if kind == PhaseOutcome {
			return w, fmt.Errorf("max does not apply to an outcome: it fires once, and the run ends")
		}
		n, via, err := p.lookupInt(raw.Max, site("max", ParamInt, nil))
		if err != nil {
			return w, fmt.Errorf("max: %v", err)
		}
		if n != UnlimitedMax && n < 1 {
			return w, fmt.Errorf("max must be >= 1, or -1 for no bound (the default), got %d%s", n, via)
		}
		w.Max = n
	}
	return w, nil
}

// observedSlugs lists the signals the engine observes on the run's merge
// requests: what a watcher or an outcome opens on, a wait stage parks on and
// a gate's auto-answer takes.
func observedSlugs() string {
	var out []string
	for _, s := range signalspec.Registry() {
		if s.Observed() {
			out = append(out, s.Slug)
		}
	}
	return strings.Join(out, ", ")
}

// validatePhases checks what spans stages: a chain's routes stay inside it,
// a rebase is published by a leased push, an outcome ends the run, and some
// route ends it.
func (p *parser) validatePhases(f *Flow, ids map[string]int) error {
	same := func(from *Stage, to string) bool {
		return routeTerminal(to) || f.Stages[ids[to]].Phase == from.Phase
	}
	for i := range f.Stages {
		s := &f.Stages[i]
		if !same(s, s.OnSuccess) {
			return p.errf(s.Line, "stage %q: on_success %q is in phase %q — a chain's routes stay inside it (end it with %q)",
				s.ID, s.OnSuccess, f.Stages[ids[s.OnSuccess]].Phase, TerminalEnd)
		}
		for kind, e := range s.Edges {
			for link := e; link != nil; link = link.Then {
				if !same(s, link.To) {
					return p.errf(s.Line, "stage %q: %s target %q is in phase %q — a chain's routes stay inside it",
						s.ID, kind, link.To, f.Stages[ids[link.To]].Phase)
				}
			}
		}
	}
	// A rebase rewrites the branch: only a leased push may publish it.
	for _, ph := range f.Phases {
		rebase, leased := 0, false
		for i := ph.First; i <= ph.Last; i++ {
			s := &f.Stages[i]
			if s.Type != StageAction {
				continue
			}
			if s.Action == actionspec.PushBranch {
				leased = true
			}
			if s.Action == actionspec.SyncTarget && s.Setting("strategy", "") == actionspec.StrategyRebase {
				rebase = s.Line
			}
		}
		if rebase > 0 && !leased {
			return p.errf(rebase, "phase %q: strategy rebase rewrites the branch — publish it with a push_branch stage in this phase (a push leased against what the run last saw), not a plain git push", ph.ID)
		}
	}
	// An outcome ends the run: nothing in it may end only the phase.
	for pi := range f.Phases {
		ph := &f.Phases[pi]
		if !ph.IsOutcome() {
			continue
		}
		for i := ph.First; i <= ph.Last; i++ {
			s := &f.Stages[i]
			if s.OnSuccess == TerminalEnd {
				return p.errf(s.Line, "stage %q: outcome %q ends the run — route to %q or %q, not %q", s.ID, ph.ID, TerminalDone, TerminalAbort, TerminalEnd)
			}
			for kind, e := range s.Edges {
				for link := e; link != nil; link = link.Then {
					if link.To == TerminalEnd {
						return p.errf(s.Line, "stage %q: %s: outcome %q ends the run — route to %q or %q, not %q", s.ID, kind, ph.ID, TerminalDone, TerminalAbort, TerminalEnd)
					}
				}
			}
		}
	}
	// At least one route ends the run (FLOWLANG §3): a flow that only ever
	// ends phases says nothing about when the work is finished.
	if !f.EndsRun() {
		line := p.keyLine("outcomes")
		if line == 0 {
			line = p.keyLine("main")
		}
		return p.errf(line, "no route ends the run: route a stage to %q, or add an outcome (outcomes: [{ id: merged, on: %s, then: %s }])", TerminalDone, signalspec.MRMerged, TerminalDone)
	}
	return nil
}

func validModel(m string) bool {
	provider, model, ok := strings.Cut(m, "/")
	if !ok || provider == "" || model == "" {
		return false
	}
	// Model strings reach harness CLIs as arguments; a strict charset means
	// they can never carry shell-meaningful characters even if an adapter's
	// quoting regresses.
	for _, r := range m {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-' || r == '/' || r == ':':
		default:
			return false
		}
	}
	return true
}

// ValidArtifactPath reports whether p is a legal repo-root-relative
// artifact path (also used by the engine to validate ask_human artifact
// refs, PLAN4 M16).
func ValidArtifactPath(p string) bool { return validArtifactPath(p) }

// validArtifactPath accepts repo-root-relative paths only.
func validArtifactPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "$") {
		return false
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func containsType(ts []StageType, t StageType) bool {
	return slices.Contains(ts, t)
}

func typeList(ts []StageType) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = string(t)
	}
	return strings.Join(parts, ", ")
}

// Rename rewrites a document's own `name:` so a copy can carry a new one.
//
// A flow names itself and that name is its id, so copying under a different
// name is a document edit, not a metadata change. The rewrite goes through the
// YAML node tree rather than a string replacement: comments, key order and
// formatting survive, and only the top-level name is touched — a stage or an
// agent called "name" is untouched.
func Rename(src, newName string) (string, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		return "", fmt.Errorf("flow document: %v", err)
	}
	root := &doc
	if root.Kind == yaml.DocumentNode && len(root.Content) == 1 {
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return "", fmt.Errorf("flow document: top level must be a mapping")
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "name" {
			continue
		}
		v := root.Content[i+1]
		v.Value = newName
		v.Tag = "!!str"
		v.Style = 0
		out, err := marshalDoc(&doc)
		if err != nil {
			return "", err
		}
		return out, nil
	}
	return "", fmt.Errorf("flow document has no top-level name")
}

func marshalDoc(doc *yaml.Node) (string, error) {
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	return b.String(), nil
}
