// Package customdef reads a workshop's custom workspace definition: the
// YAML document a workshop sets up its workspace with, in place of a
// repository's devcontainer.
//
//	version: 1
//	on_sandbox_start:
//	  as_root: |
//	    apt-get update && apt-get install -y postgresql-client
//	on_workspace_create:
//	  as_user: |
//	    pnpm install --frozen-lockfile
//
// The keys say when and who: each moment takes the one key shown, so the
// format itself keeps root to the sandbox's start. Anything else (an
// unknown key, as_root at workspace creation, a script that is not text) is
// refused, the error naming the key and its line.
package customdef

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"

	"apothecary/internal/ports/envport"
)

// Version is the document's only version.
const Version = 1

// MaxScript is the most a script may hold (bytes): a document is a setup,
// not a program; a long one belongs in the repository, called from here.
const MaxScript = 64 << 10

// The moments, and the one key each takes.
const (
	keyVersion   = "version"
	keyStart     = "on_sandbox_start"
	keyCreate    = "on_workspace_create"
	keyAsRoot    = "as_root"
	keyAsUser    = "as_user"
	knownTopKeys = "version, on_sandbox_start, on_workspace_create"
)

// Parse reads doc. An empty document is an error: a custom workspace says
// at least its version.
func Parse(doc string) (envport.CustomWorkspace, error) {
	var out envport.CustomWorkspace
	if strings.TrimSpace(doc) == "" {
		return out, errors.New("the document is empty: it starts with version: 1")
	}
	var root yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader([]byte(doc)))
	if err := dec.Decode(&root); errors.Is(err, io.EOF) {
		return out, errors.New("the document is empty: it starts with version: 1")
	} else if err != nil {
		return out, fmt.Errorf("not YAML: %s", strings.TrimPrefix(err.Error(), "yaml: "))
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err == nil {
		return out, fmt.Errorf("line %d: one document only (a --- starts a second one)", extra.Line)
	}
	top := root.Content[0]
	if top.Kind != yaml.MappingNode {
		return out, fmt.Errorf("line %d: the document is a set of keys (%s)", top.Line, knownTopKeys)
	}
	seen := map[string]bool{}
	version := false
	for i := 0; i+1 < len(top.Content); i += 2 {
		k, v := top.Content[i], top.Content[i+1]
		if seen[k.Value] {
			return out, fmt.Errorf("line %d: %s is given twice", k.Line, k.Value)
		}
		seen[k.Value] = true
		switch k.Value {
		case keyVersion:
			if v.Kind != yaml.ScalarNode || v.Value != fmt.Sprint(Version) {
				return out, fmt.Errorf("line %d: version: %s is not one this engine reads (it reads %d)", v.Line, v.Value, Version)
			}
			version = true
		case keyStart:
			s, err := moment(k, v, keyAsRoot, keyAsUser,
				"a script as the user runs when the workspace is made: on_workspace_create.as_user")
			if err != nil {
				return out, err
			}
			out.OnSandboxStart = s
		case keyCreate:
			s, err := moment(k, v, keyAsUser, keyAsRoot,
				"root runs only at the sandbox's start, before anything of the agent's: on_sandbox_start.as_root")
			if err != nil {
				return out, err
			}
			out.OnWorkspaceCreate = s
		default:
			return out, fmt.Errorf("line %d: unknown key %q (the keys are %s)", k.Line, k.Value, knownTopKeys)
		}
	}
	if !version {
		return out, fmt.Errorf("line %d: version is missing: the document starts with version: %d", top.Line, Version)
	}
	return out, nil
}

// moment reads one moment's mapping: want is the key it takes; other, the
// key of the other moment, gets hint instead of "unknown".
func moment(k, v *yaml.Node, want, other, hint string) (string, error) {
	if v.Kind == yaml.ScalarNode && v.Tag == "!!null" {
		return "", nil
	}
	if v.Kind != yaml.MappingNode {
		return "", fmt.Errorf("line %d: %s holds %s: its script", v.Line, k.Value, want)
	}
	script := ""
	for i := 0; i+1 < len(v.Content); i += 2 {
		sk, sv := v.Content[i], v.Content[i+1]
		switch sk.Value {
		case want:
			if script != "" {
				return "", fmt.Errorf("line %d: %s.%s is given twice", sk.Line, k.Value, want)
			}
			if sv.Kind != yaml.ScalarNode || (sv.Tag != "!!str" && sv.Tag != "!!null") {
				return "", fmt.Errorf("line %d: %s.%s is a script: text (a block with |)", sv.Line, k.Value, want)
			}
			if len(sv.Value) > MaxScript {
				return "", fmt.Errorf("line %d: %s.%s is %d bytes, at most %d: call a script in the repository from here", sv.Line, k.Value, want, len(sv.Value), MaxScript)
			}
			script = sv.Value
		case other:
			return "", fmt.Errorf("line %d: %s takes %s only: %s", sk.Line, k.Value, want, hint)
		default:
			return "", fmt.Errorf("line %d: unknown key %q under %s (it takes %s)", sk.Line, sk.Value, k.Value, want)
		}
	}
	return script, nil
}
