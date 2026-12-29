package help

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/bkaOG/dockervm/internal/config"
)

func TestRenderTextOverview(t *testing.T) {
	var buf bytes.Buffer
	if err := RenderText(&buf, ""); err != nil {
		t.Fatalf("RenderText: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"Commands:", "build", "run", "nomad", "proxmox", "Conventions:", "--llm"} {
		if !strings.Contains(out, want) {
			t.Errorf("overview missing %q", want)
		}
	}
}

func TestRenderTextCommand(t *testing.T) {
	var buf bytes.Buffer
	if err := RenderText(&buf, "build"); err != nil {
		t.Fatalf("RenderText: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"dockervm build", "--disk-size", "build.diskSize", "--ssh", "Examples:"} {
		if !strings.Contains(out, want) {
			t.Errorf("build help missing %q", want)
		}
	}
}

func TestRenderTextConfig(t *testing.T) {
	var buf bytes.Buffer
	if err := RenderText(&buf, "config"); err != nil {
		t.Fatalf("RenderText: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"build.diskSize", "build.ssh.enabled", "proxmox.vmid", "Example:"} {
		if !strings.Contains(out, want) {
			t.Errorf("config help missing %q", want)
		}
	}
}

func TestRenderUnknownTopic(t *testing.T) {
	var buf bytes.Buffer
	if err := RenderText(&buf, "bogus"); err == nil {
		t.Error("expected error for unknown topic")
	}
	if err := RenderJSON(&buf, "bogus"); err == nil {
		t.Error("expected JSON error for unknown topic")
	}
}

func TestRenderLLMMarkdown(t *testing.T) {
	var buf bytes.Buffer
	if err := RenderMarkdown(&buf, "", true); err != nil {
		t.Fatalf("RenderMarkdown: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"# dockervm — complete LLM reference",
		"## Conventions",
		"### dockervm build",
		"### dockervm run",
		"### dockervm nomad",
		"### dockervm proxmox",
		"## YAML config file",
		"mlkem768x25519-sha256",
		"## Exit codes",
		"build.restart.policy",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("LLM doc missing %q", want)
		}
	}
}

func TestRenderJSON(t *testing.T) {
	var buf bytes.Buffer
	if err := RenderJSON(&buf, ""); err != nil {
		t.Fatalf("RenderJSON: %v", err)
	}
	var doc Doc
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if len(doc.Commands) == 0 || len(doc.ConfigFields) == 0 || len(doc.ExitCodes) == 0 {
		t.Errorf("JSON doc incomplete: %+v", doc)
	}

	buf.Reset()
	if err := RenderJSON(&buf, "build"); err != nil {
		t.Fatal(err)
	}
	var cmd CommandDoc
	if err := json.Unmarshal(buf.Bytes(), &cmd); err != nil {
		t.Fatal(err)
	}
	if cmd.Name != "build" || len(cmd.Flags) == 0 {
		t.Errorf("command JSON = %+v", cmd)
	}
}

// TestConfigFieldsDocumented guards against documentation drift: every YAML
// field in internal/config must appear in the help data (and vice versa).
func TestConfigFieldsDocumented(t *testing.T) {
	documented := map[string]bool{}
	for _, f := range configFields {
		documented[f.Path] = true
	}
	actual := map[string]bool{}
	collectYAMLPaths(reflect.TypeOf(config.File{}), "", actual)

	for path := range actual {
		if !documented[path] {
			t.Errorf("config field %q is not documented in help data", path)
		}
	}
	for path := range documented {
		if !actual[path] {
			t.Errorf("help documents %q but no such config field exists", path)
		}
	}
}

func collectYAMLPaths(t reflect.Type, prefix string, out map[string]bool) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("yaml")
		if tag == "" || tag == "-" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		path := name
		if prefix != "" {
			path = prefix + "." + name
		}
		ft := f.Type
		if ft.Kind() == reflect.Ptr {
			ft = ft.Elem()
		}
		if ft.Kind() == reflect.Struct {
			collectYAMLPaths(ft, path, out)
		} else {
			out[path] = true
		}
	}
}

// TestCommandFlagsHaveConfigKeys ensures documented flags map to config keys
// where a config equivalent exists. CLI-only diagnostics flags (--verbose,
// --log-format) and the help/version commands are exempt.
func TestCommandFlagsHaveConfigKeys(t *testing.T) {
	cliOnly := map[string]bool{"config": true, "verbose": true, "log-format": true}
	for _, c := range commands {
		for _, f := range c.Flags {
			if cliOnly[f.Name] || c.Name == "help" || c.Name == "version" {
				continue
			}
			if f.Config == "" {
				t.Errorf("command %s flag --%s has no config key documented", c.Name, f.Name)
			}
		}
	}
}
