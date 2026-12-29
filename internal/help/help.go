// Package help provides versatile, multi-format documentation for the
// dockervm CLI: per-command text help, a config file reference, comprehensive
// LLM-optimized markdown, and structured JSON — all rendered from one
// curated data set (data.go).
package help

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// FlagDoc documents one command-line flag and its config file equivalent.
type FlagDoc struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Default string `json:"default"`
	Usage   string `json:"usage"`
	Config  string `json:"configKey,omitempty"`
}

// CommandDoc documents one CLI command.
type CommandDoc struct {
	Name     string    `json:"name"`
	Usage    string    `json:"usage"`
	Short    string    `json:"short"`
	Long     string    `json:"long,omitempty"`
	Flags    []FlagDoc `json:"flags,omitempty"`
	Examples []string  `json:"examples,omitempty"`
}

// FieldDoc documents one YAML config file field.
type FieldDoc struct {
	Path        string `json:"path"`
	Type        string `json:"type"`
	Description string `json:"description"`
}

// ExitCodeDoc documents one process exit code.
type ExitCodeDoc struct {
	Code    int    `json:"code"`
	Meaning string `json:"meaning"`
}

// Doc is the complete documentation data set.
type Doc struct {
	Overview      string        `json:"overview"`
	Conventions   []string      `json:"conventions"`
	Commands      []CommandDoc  `json:"commands"`
	ConfigFields  []FieldDoc    `json:"configFields"`
	ConfigExample string        `json:"configExample"`
	ExitCodes     []ExitCodeDoc `json:"exitCodes"`
}

// FindCommand returns the documentation for a command name.
func FindCommand(name string) *CommandDoc {
	for i := range commands {
		if commands[i].Name == name {
			return &commands[i]
		}
	}
	return nil
}

// RenderText writes human-oriented text help. topic may be "", a command
// name, or "config".
func RenderText(w io.Writer, topic string) error {
	switch topic {
	case "":
		fmt.Fprintf(w, "dockervm — turn Docker images into tiny VM images for KVM, Nomad, and Proxmox\n\n")
		fmt.Fprintf(w, "%s\n", overview)
		fmt.Fprintf(w, "\nCommands:\n")
		for _, c := range commands {
			fmt.Fprintf(w, "  %-10s %s\n", c.Name, c.Short)
		}
		fmt.Fprintf(w, "\nConventions:\n")
		for _, c := range conventions {
			fmt.Fprintf(w, "  - %s\n", c)
		}
		fmt.Fprintf(w, "\nRun \"dockervm help <command>\" for command details, \"dockervm help config\"\n")
		fmt.Fprintf(w, "for the YAML config reference, or \"dockervm help --llm\" for the complete\n")
		fmt.Fprintf(w, "LLM-optimized documentation (also available as JSON via --format json).\n")
		return nil
	case "config":
		renderConfigText(w)
		return nil
	}
	c := FindCommand(topic)
	if c == nil {
		return fmt.Errorf("unknown help topic %q (try: build, run, nomad, proxmox, help, version, config)", topic)
	}
	fmt.Fprintf(w, "%s\n\n%s\n", c.Usage, c.Short)
	if c.Long != "" {
		fmt.Fprintf(w, "\n%s\n", c.Long)
	}
	if len(c.Flags) > 0 {
		fmt.Fprintf(w, "\nFlags (config file key in parentheses; flags override config values):\n")
		for _, f := range c.Flags {
			cfg := ""
			if f.Config != "" {
				cfg = "  [" + f.Config + "]"
			}
			fmt.Fprintf(w, "  --%-22s %-8s default=%-24q %s%s\n", f.Name, f.Type, f.Default, f.Usage, cfg)
		}
	}
	if len(c.Examples) > 0 {
		fmt.Fprintf(w, "\nExamples:\n")
		for _, e := range c.Examples {
			fmt.Fprintf(w, "  $ %s\n", e)
		}
	}
	return nil
}

func renderConfigText(w io.Writer) {
	fmt.Fprintf(w, "YAML config file reference\n\n")
	fmt.Fprintf(w, "Discovery: --config FILE, else ./dockervm.yaml or ./dockervm.yml when present.\n")
	fmt.Fprintf(w, "Precedence: explicit CLI flags > config file > built-in defaults.\n")
	fmt.Fprintf(w, "Unknown fields are rejected (strict parsing).\n\nFields:\n")
	for _, f := range configFields {
		fmt.Fprintf(w, "  %-38s %-10s %s\n", f.Path, f.Type, f.Description)
	}
	fmt.Fprintf(w, "\nExample:\n\n%s\n", configExample)
}

// RenderMarkdown writes markdown documentation. When llm is true and topic
// is empty, the comprehensive single-document LLM reference is rendered.
func RenderMarkdown(w io.Writer, topic string, llm bool) error {
	if llm && topic == "" {
		renderLLMMarkdown(w)
		return nil
	}
	if topic == "config" {
		fmt.Fprintf(w, "# Config file reference\n\n")
		fmt.Fprintf(w, "Discovery: `--config FILE`, else `./dockervm.yaml` / `./dockervm.yml`. ")
		fmt.Fprintf(w, "Precedence: **CLI flags > config file > built-in defaults**. Unknown fields are rejected.\n\n")
		fmt.Fprintf(w, "| Field | Type | Description |\n|---|---|---|\n")
		for _, f := range configFields {
			fmt.Fprintf(w, "| `%s` | %s | %s |\n", f.Path, f.Type, f.Description)
		}
		fmt.Fprintf(w, "\n## Example\n\n```yaml\n%s```\n", configExample)
		return nil
	}
	if topic == "" {
		fmt.Fprintf(w, "# dockervm\n\n%s\n\n", overview)
		for _, c := range commands {
			fmt.Fprintf(w, "- `%s` — %s\n", c.Name, c.Short)
		}
		return nil
	}
	c := FindCommand(topic)
	if c == nil {
		return fmt.Errorf("unknown help topic %q", topic)
	}
	fmt.Fprintf(w, "# dockervm %s\n\n```\n%s\n```\n\n%s\n", c.Name, c.Usage, c.Short)
	if c.Long != "" {
		fmt.Fprintf(w, "\n%s\n", c.Long)
	}
	if len(c.Flags) > 0 {
		fmt.Fprintf(w, "\n## Flags\n\n| Flag | Type | Default | Config key | Description |\n|---|---|---|---|---|\n")
		for _, f := range c.Flags {
			fmt.Fprintf(w, "| `--%s` | %s | `%s` | `%s` | %s |\n", f.Name, f.Type, f.Default, f.Config, f.Usage)
		}
	}
	if len(c.Examples) > 0 {
		fmt.Fprintf(w, "\n## Examples\n\n```sh\n")
		for _, e := range c.Examples {
			fmt.Fprintf(w, "%s\n", e)
		}
		fmt.Fprintf(w, "```\n")
	}
	return nil
}

// renderLLMMarkdown renders the comprehensive single-document reference
// intended for LLM consumption: everything an agent needs to operate the
// CLI correctly without further queries.
func renderLLMMarkdown(w io.Writer) {
	fmt.Fprintf(w, "# dockervm — complete LLM reference\n\n")
	fmt.Fprintf(w, "%s\n\n", overview)
	fmt.Fprintf(w, "## Conventions\n\n")
	for _, c := range conventions {
		fmt.Fprintf(w, "- %s\n", c)
	}
	fmt.Fprintf(w, "\n## Commands\n\n")
	for _, c := range commands {
		fmt.Fprintf(w, "### dockervm %s\n\n```\n%s\n```\n\n%s\n", c.Name, c.Usage, c.Short)
		if c.Long != "" {
			fmt.Fprintf(w, "\n%s\n", c.Long)
		}
		if len(c.Flags) > 0 {
			fmt.Fprintf(w, "\n| Flag | Type | Default | Config key | Description |\n|---|---|---|---|---|\n")
			for _, f := range c.Flags {
				fmt.Fprintf(w, "| `--%s` | %s | `%s` | `%s` | %s |\n", f.Name, f.Type, f.Default, f.Config, f.Usage)
			}
		}
		if len(c.Examples) > 0 {
			fmt.Fprintf(w, "\nExamples:\n\n```sh\n")
			for _, e := range c.Examples {
				fmt.Fprintf(w, "%s\n", e)
			}
			fmt.Fprintf(w, "```\n")
		}
		fmt.Fprintf(w, "\n")
	}
	fmt.Fprintf(w, "## YAML config file\n\n")
	fmt.Fprintf(w, "Discovery: `--config FILE`, else `./dockervm.yaml` / `./dockervm.yml`. ")
	fmt.Fprintf(w, "Precedence: **CLI flags > config file > built-in defaults**. Unknown fields are rejected.\n\n")
	fmt.Fprintf(w, "| Field | Type | Description |\n|---|---|---|\n")
	for _, f := range configFields {
		fmt.Fprintf(w, "| `%s` | %s | %s |\n", f.Path, f.Type, f.Description)
	}
	fmt.Fprintf(w, "\n### Full example\n\n```yaml\n%s```\n", configExample)
	fmt.Fprintf(w, "\n## Exit codes\n\n")
	for _, e := range exitCodes {
		fmt.Fprintf(w, "- `%d`: %s\n", e.Code, e.Meaning)
	}
}

// RenderJSON writes the structured documentation as JSON. topic may be "",
// a command name, or "config".
func RenderJSON(w io.Writer, topic string) error {
	var v any
	switch topic {
	case "":
		v = Doc{
			Overview:      overview,
			Conventions:   conventions,
			Commands:      commands,
			ConfigFields:  configFields,
			ConfigExample: configExample,
			ExitCodes:     exitCodes,
		}
	case "config":
		v = struct {
			Fields  []FieldDoc `json:"fields"`
			Example string     `json:"example"`
		}{configFields, configExample}
	default:
		c := FindCommand(topic)
		if c == nil {
			return fmt.Errorf("unknown help topic %q", topic)
		}
		v = c
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// ensure strings import is used even if renderers change.
var _ = strings.TrimSpace
