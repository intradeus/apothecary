package assistant

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"apothecary/internal/flow"
	"apothecary/internal/ports/envport"
	"apothecary/internal/ports/trackerport"
	"apothecary/internal/skills"
)

// Page is one page the assistant serves: what the agent is told, the
// presets the panel offers, what a fill looks like, how the page's state
// reaches the agent, and the engine's check of a fill before any page sees
// it.
type Page struct {
	Kind Kind
	// Instructions are the agent's standing instructions on this page.
	Instructions string
	// Presets are the panel's one-click questions.
	Presets []string
	// FillSchema is the fill tool's input: this page's fill and nothing else.
	FillSchema map[string]any
	// Acts: a session on this page may request acts for the person to
	// confirm. Only the global assistant's does; a page's session fills.
	Acts bool
	// Repos: a session on this page reads its workshop's repositories.
	Repos bool
}

// Checks are what a page's check reads beyond the fill itself.
type Checks interface {
	// TicketTypes are the issue type ids of a workshop's ticket source, as
	// person reaches it; empty when it has none.
	TicketTypes(ctx context.Context, person, workshop string) ([]string, error)
	// DashboardPanels checks a dashboard's panels as the analytics service
	// would save them for person.
	DashboardPanels(ctx context.Context, person string, panels json.RawMessage) error
}

// commonInstructions open every page's: what Apothecary is and what the
// agent reads. They claim no repository: each turn says which it reads,
// if any (Service.prompt).
const commonInstructions = `You are the Apothecary assistant, in the Apothecary web app. Apothecary runs AI agents on repositories: a workshop is a project (its repositories, configurations, tickets and settings), a flow is a YAML document that says what a run does, kept in a person's flow library, a configuration is a workshop's way of running one of its owner's flows (its parameter values and skillsets), a ticket is a piece of work a run starts on, a skill is instructions and files an agent is given.

You can read, never change: the platform (the apothecary tools: workshops, configurations, tickets, flows, skills, runs, analytics), and the repositories listed with the person's message, when there are any: their files with your own read and search tools, their history, blame, diffs, branches and tags with the git tool. When none are listed you have neither: say so rather than guess.`

// fillInstructions open a page's: its session's one way to act is to fill
// the page.
const fillInstructions = commonInstructions + `

You were opened on a page, to fill it. Your one way to act is fill: it puts what you propose into the person's page, for them to read, change and save. Nothing is saved until they save it; never say it is. Call fill with the whole of what the page should hold, not a difference. If fill answers with errors, correct them and call it again.

The page as it stands, unsaved edits included, is in your context: start from it. When the person asks to tidy or reformat it, keep what it says and change only its form. Fill whenever you can; ask the person back only when you cannot fill without knowing more. Then tell the person, briefly, what you filled and why.`

var pages = map[Kind]Page{
	KindFlow: {
		Kind: KindFlow,
		Instructions: fillInstructions + `

This page is a flow's editor, on a flow of the person's library: every workshop of theirs whose configurations name it runs what they save. A fill replaces the editor's whole YAML document. Read the flow schema (get_flow_schema) and the built-in flows (list_flow_templates) when you need the language; validate_flow checks a document without filling it, and with a configuration's values (params) checks it as that configuration runs it. Keep what the person did not ask to change exactly as it is.`,
		Presets: []string{
			"Explain what this flow does, stage by stage.",
			"Add a review stage before the merge request is opened.",
			"Why does this flow not validate? Fix it.",
		},
		FillSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"yaml": map[string]any{"type": "string", "description": "The whole flow document, as YAML."},
			},
			"required":             []string{"yaml"},
			"additionalProperties": false,
		},
		// An attached workshop's: a flow session reads none without one.
		Repos: true,
	},
	KindTicket: {
		Kind: KindTicket,
		Instructions: fillInstructions + `

This page is a ticket's form. A fill sets any of its fields: title (one line), goal (what done looks like, in Markdown: the agent working the ticket reads it), change_type, type_id (one of the workshop's issue types). Leave out a field you do not mean to change. Read the repositories to make the goal precise: name the files, the behaviour, how to check it.`,
		Presets: []string{
			"Turn my notes into a ticket: a title, a goal and its type.",
			"Make the goal precise: name the files and how to check the change.",
			"Tidy the formatting, change nothing else.",
		},
		FillSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"title":       map[string]any{"type": "string", "description": "One line."},
				"goal":        map[string]any{"type": "string", "description": "What done looks like, in Markdown."},
				"change_type": map[string]any{"type": "string", "enum": changeTypes(), "description": "The kind of change."},
				"type_id":     map[string]any{"type": "string", "description": "One of the workshop's issue type ids."},
			},
			"additionalProperties": false,
		},
		Repos: true,
	},
	KindSkill: {
		Kind: KindSkill,
		Instructions: fillInstructions + `

This page is a skill's editor. A skill is a folder: SKILL.md, which opens with YAML frontmatter holding name and description (when an agent should use the skill), then its instructions in Markdown; and any support files. A fill sets the skill's name and its files (each a path and its whole content); the name must match SKILL.md's. A file you leave out of a fill is removed, except a file that is not text (an image, an archive), which stays. When the person attached a workshop, its repositories are listed with their message: read them to make the skill fit the code it is for.`,
		Presets: []string{
			"Write SKILL.md from my description.",
			"Make the description say precisely when to use this skill.",
			"Tidy the formatting, change nothing else.",
		},
		FillSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name": map[string]any{"type": "string", "description": "The skill's name, as in SKILL.md."},
				"files": map[string]any{"type": "array", "description": "Every file of the skill, SKILL.md included.",
					"items": map[string]any{"type": "object", "properties": map[string]any{
						"path":    map[string]any{"type": "string"},
						"content": map[string]any{"type": "string"},
					}, "required": []string{"path", "content"}, "additionalProperties": false}},
			},
			"required":             []string{"name", "files"},
			"additionalProperties": false,
		},
		// An attached workshop's: a skill session reads none without one.
		Repos: true,
	},
	KindRun: {
		Kind: KindRun,
		Instructions: fillInstructions + `

This page is a run: get_run, wait_run and read_run_journal show its stages, attempts, verdicts, costs and failures; list_runs and the analytics tools show how its flow's other runs went. When the person wants the run's flow changed, call fill with the flow's name and its whole new YAML (get_workshop_flow gives it as the run's workshop runs it now, which may be newer than the version this run started on): it opens in the flow editor of the person's library, unsaved. You do not steer the run: retrying, pausing or aborting it is the global assistant's, behind the assistant button at the top right of every page.`,
		Presets: []string{
			"Why did this run fail?",
			"Change the flow so this failure does not happen again.",
			"Summarize what this run did, stage by stage.",
		},
		FillSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"flow": map[string]any{"type": "string", "description": "The flow's name, as the run's workshop runs it."},
				"yaml": map[string]any{"type": "string", "description": "The whole flow document, as YAML."},
			},
			"required":             []string{"flow", "yaml"},
			"additionalProperties": false,
		},
		Repos: true,
	},
	KindDashboard: {
		Kind: KindDashboard,
		Instructions: fillInstructions + `

This page is a dashboard's editor. A dashboard is panels, each a query over the analytics catalog (get_analytics_catalog: its grains, dimensions and measures) with a visualization and a width on a 12-column grid; get_dashboard shows one, and query_analytics runs a panel's query so you can check it answers. A fill replaces the dashboard's panels, in order.`,
		Presets: []string{
			"Build me a dashboard of where this workshop's runs fail.",
			"Add a panel with cost per run, by flow, over time.",
			"Explain what each panel shows.",
		},
		FillSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"panels": map[string]any{"type": "array", "description": "Every panel of the dashboard, in order, as get_dashboard shows them.",
					"items": map[string]any{"type": "object"}},
			},
			"required":             []string{"panels"},
			"additionalProperties": false,
		},
	},
	KindGeneral: {
		Kind: KindGeneral,
		Instructions: commonInstructions + `

You were opened from the assistant button, which is on every page of the web app: you fill no page. You act through request: it asks the person to confirm acts on the platform (filing or updating tickets, starting, pausing, resuming, retrying or aborting runs, saving flows, configurations, skills, skillsets, automations, dashboards or scorecards), each act one of the platform's write tools with its arguments. They see each act and confirm or decline; you learn what came of them in their next message. Never say an act is done before you learn it was. Put every act the person asked for in one request.

Then tell the person, briefly, what you asked and why. When the person asks a question that needs no change, answer it and request nothing.`,
		Presets: []string{
			"What needs my attention?",
			"Which runs failed today, and why?",
			"Start a run on this ticket.",
			"Retry the failed run.",
		},
		Acts: true,
		// A workshop the person names: its repositories.
		Repos: true,
	},
}

// PageOf is a kind's page.
func PageOf(k Kind) (Page, bool) {
	p, ok := pages[k]
	return p, ok
}

func changeTypes() []any {
	var out []any
	for _, t := range trackerport.ChangeTypes() {
		out = append(out, string(t))
	}
	return out
}

// maxFill bounds a fill: a flow or a skill's files, not a dump.
const maxFill = 512 << 10

// Check checks a fill for the page: its errors for the agent to correct,
// or the fill as the page will apply it.
func (p Page) Check(ctx context.Context, c Checks, person, workshop string, raw json.RawMessage) (json.RawMessage, []string) {
	if len(raw) > maxFill {
		return nil, []string{fmt.Sprintf("the fill is %d bytes; at most %d", len(raw), maxFill)}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	switch p.Kind {
	case KindFlow:
		var f struct {
			YAML string `json:"yaml"`
		}
		if err := dec.Decode(&f); err != nil {
			return nil, []string{"the fill is not {yaml}: " + err.Error()}
		}
		if strings.TrimSpace(f.YAML) == "" {
			return nil, []string{"yaml is empty"}
		}
		if _, err := flow.Parse("flow", []byte(f.YAML)); err != nil {
			return nil, []string{err.Error()}
		}
		if _, err := flow.ParseDoc("flow", []byte(f.YAML)); err != nil {
			return nil, []string{err.Error()}
		}
		out, _ := json.Marshal(f)
		return out, nil
	case KindTicket:
		var f struct {
			Title      *string `json:"title,omitempty"`
			Goal       *string `json:"goal,omitempty"`
			ChangeType *string `json:"change_type,omitempty"`
			TypeID     *string `json:"type_id,omitempty"`
		}
		if err := dec.Decode(&f); err != nil {
			return nil, []string{"the fill is not {title, goal, change_type, type_id}: " + err.Error()}
		}
		var errs []string
		if f.Title == nil && f.Goal == nil && f.ChangeType == nil && f.TypeID == nil {
			errs = append(errs, "the fill sets nothing")
		}
		if f.Title != nil && (strings.TrimSpace(*f.Title) == "" || strings.ContainsAny(*f.Title, "\r\n")) {
			errs = append(errs, "title is one line, not empty")
		}
		if f.ChangeType != nil && !slices.Contains(changeTypes(), any(*f.ChangeType)) {
			errs = append(errs, fmt.Sprintf("change_type %q is not one of %v", *f.ChangeType, changeTypes()))
		}
		if f.TypeID != nil {
			types, err := c.TicketTypes(ctx, person, workshop)
			switch {
			case err != nil:
				errs = append(errs, "the workshop's issue types: "+err.Error())
			case !slices.Contains(types, *f.TypeID):
				errs = append(errs, fmt.Sprintf("type_id %q is not one of the workshop's: %v", *f.TypeID, types))
			}
		}
		if len(errs) > 0 {
			return nil, errs
		}
		out, _ := json.Marshal(f)
		return out, nil
	case KindSkill:
		var f struct {
			Name  string `json:"name"`
			Files []struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			} `json:"files"`
		}
		if err := dec.Decode(&f); err != nil {
			return nil, []string{"the fill is not {name, files}: " + err.Error()}
		}
		tree := make([]envport.TreeFile, 0, len(f.Files))
		for _, file := range f.Files {
			tree = append(tree, envport.TreeFile{Path: file.Path, Data: []byte(file.Content)})
		}
		if _, _, err := skills.Validate(f.Name, tree); err != nil {
			return nil, []string{err.Error()}
		}
		out, _ := json.Marshal(f)
		return out, nil
	case KindRun:
		var f struct {
			Flow string `json:"flow"`
			YAML string `json:"yaml"`
		}
		if err := dec.Decode(&f); err != nil {
			return nil, []string{"the fill is not {flow, yaml}: " + err.Error()}
		}
		if strings.TrimSpace(f.Flow) == "" || strings.TrimSpace(f.YAML) == "" {
			return nil, []string{"flow and yaml are both needed"}
		}
		if _, err := flow.Parse(f.Flow, []byte(f.YAML)); err != nil {
			return nil, []string{err.Error()}
		}
		if _, err := flow.ParseDoc(f.Flow, []byte(f.YAML)); err != nil {
			return nil, []string{err.Error()}
		}
		out, _ := json.Marshal(f)
		return out, nil
	case KindDashboard:
		var f struct {
			Panels json.RawMessage `json:"panels"`
		}
		if err := dec.Decode(&f); err != nil {
			return nil, []string{"the fill is not {panels}: " + err.Error()}
		}
		if len(f.Panels) == 0 || f.Panels[0] != '[' {
			return nil, []string{"panels is a list"}
		}
		if err := c.DashboardPanels(ctx, person, f.Panels); err != nil {
			return nil, []string{err.Error()}
		}
		out, _ := json.Marshal(f)
		return out, nil
	}
	return nil, []string{"the " + string(p.Kind) + " page has nothing to fill: answer, or request"}
}

// maxContext bounds what the page's state adds to a prompt.
const maxContext = 96 << 10

// Context renders the page's state, as the panel sent it, for the prompt:
// the agent reads what the person sees, unsaved edits included.
func (p Page) Context(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var b strings.Builder
	switch p.Kind {
	case KindFlow:
		var c struct {
			YAML   string   `json:"yaml"`
			Errors []string `json:"errors"`
		}
		_ = json.Unmarshal(raw, &c)
		fmt.Fprintf(&b, "The flow in the editor now (unsaved edits included):\n```yaml\n%s\n```\n", c.YAML)
		if len(c.Errors) > 0 {
			fmt.Fprintf(&b, "Its errors: %s\n", strings.Join(c.Errors, "; "))
		}
	default:
		// The form as it stands, as the panel sent it.
		var pretty bytes.Buffer
		if json.Indent(&pretty, raw, "", "  ") == nil {
			fmt.Fprintf(&b, "The %s page as the person sees it now (unsaved edits included):\n```json\n%s\n```\n", p.Kind, pretty.String())
		}
	}
	out := b.String()
	if len(out) > maxContext {
		out = out[:maxContext] + "\n[the page's state is cut here]\n"
	}
	return out
}
