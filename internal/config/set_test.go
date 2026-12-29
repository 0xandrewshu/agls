package config

import (
	"strings"
	"testing"
)

func TestSetValue(t *testing.T) {
	for _, c := range []struct{ name, text, key, value, want string }{
		{"empty file", "", "enable_ai", "true", "[summary]\nenable_ai = true\n"},
		{"new section", "[general]\nalways_all_hosts = true", "enable_ai", "true", "[general]\nalways_all_hosts = true\n\n[summary]\nenable_ai = true\n"},
		{"keeps comments", "[summary] # s\n  enable_ai = false # why\n# end", "enable_ai", "true", "[summary] # s\n  enable_ai = true # why\n# end"},
		{"uncomments the example", "[general]\n# agls\n#default_command = \"tui\"\n", "default_command", "live", "[general]\n# agls\ndefault_command = \"live\"\n"},
		{"a set value over an example", "[general]\n#default_command = \"tui\"\ndefault_command = 'tui'", "default_command", "live", "[general]\n#default_command = \"tui\"\ndefault_command = \"live\""},
		{"missing from its section", "[general]\n\n[summary]\n", "general.always_all_hosts", "true", "[general]\nalways_all_hosts = true\n\n[summary]\n"},
		{"stays in its section", "[general]\n[update]\n#default_command = 1\n", "default_command", "tui", "[general]\ndefault_command = \"tui\"\n[update]\n#default_command = 1\n"},
		{"other case", "[Summary]\nEnable_AI = false", "enable_ai", "true", "[Summary]\nEnable_AI = true"},
		{"fixes a bad value", "[general]\ndefault_command = \"nope\"", "default_command", "tui", "[general]\ndefault_command = \"tui\""},
		{"hosts stay", "[[hosts]]\nname = \"a\"\n", "rex", "false", "[[hosts]]\nname = \"a\"\n\n[discovery]\nrex = false\n"},
	} {
		s, err := ParseSetting(c.key, c.value)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got, err := SetValue(c.text, s); err != nil || got != c.want {
			t.Errorf("%s: %v, got:\n%s\nwant:\n%s", c.name, err, got, c.want)
		}
	}
}

func TestSetValueRefuses(t *testing.T) {
	for _, c := range []struct{ name, text, key, value, want string }{
		{"unknown", "", "enable_a", "true", "unknown setting"},
		{"wrong section", "", "general.enable_ai", "true", "belongs under [summary]"},
		{"not a boolean", "", "enable_ai", "yes", "must be true or false"},
		{"value not allowed", "", "default_command", "update", "must be one of"},
		{"channel not allowed", "", "channel", "nope", "[update] channel"},
		{"broken file", "x = ", "enable_ai", "true", "toml: line 1"},
		{"another error in the file", "typo = 1", "enable_ai", "true", `unknown setting "typo"`},
		{"dotted key", "summary.enable_ai = false", "enable_ai", "true", "by hand"},
		{"inline table", "summary = {enable_ai = false}", "enable_ai", "true", "by hand"},
		{"inside a long string", "x = '''\n[summary]\nenable_ai = false\n'''", "enable_ai", "true", "by hand"},
	} {
		s, err := ParseSetting(c.key, c.value)
		if err == nil {
			_, err = SetValue(c.text, s)
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q", c.name, err, c.want)
		}
	}
}

// Every setting has a type that ParseSetting knows, and lands where the config is read from.
func TestSetEverySetting(t *testing.T) {
	text := map[string]string{"default_command": "tui", "channel": "rc", "rc_repo": "acme/agls", "dev_repo": "acme/agls"}
	for key := range sections {
		value := "true"
		if v, ok := text[key]; ok {
			value = v
		}
		s, err := ParseSetting(key, value)
		if err == nil {
			_, err = SetValue("", s)
		}
		if err != nil {
			t.Errorf("%s: %v", key, err)
		}
	}
}
