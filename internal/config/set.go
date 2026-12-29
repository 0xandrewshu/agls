package config

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// textSettings are the settings that hold text. The others are true or false.
var textSettings = []string{"default_command", "channel", "rc_repo", "dev_repo"}

// errByHand is for a file laid out in a way that SetValue can't edit safely.
var errByHand = errors.New("the file is laid out in a way this command can't edit; change it by hand")

// Setting is a setting outside [[hosts]] and a value for it.
type Setting struct {
	Section, Key string
	Value        any // a bool or a string
}

// Line is the setting as a line of the config file.
func (s Setting) Line() string { return s.Key + " = " + s.literal() }

func (s Setting) literal() string {
	if text, ok := s.Value.(string); ok {
		return strconv.Quote(text)
	}
	return fmt.Sprint(s.Value)
}

// ParseSetting reads a setting's name, with or without its section, and its value.
func ParseSetting(name, value string) (Setting, error) {
	section, key, dotted := strings.Cut(name, ".")
	if !dotted {
		section, key = "", name
	}
	want, ok := sections[key]
	if !ok {
		return Setting{}, fmt.Errorf("unknown setting %q; the settings are %s", name, strings.Join(slices.Sorted(maps.Keys(sections)), ", "))
	}
	if dotted && section != want {
		return Setting{}, fmt.Errorf("setting %q belongs under [%s]", name, want)
	}
	s := Setting{Section: want, Key: key, Value: value}
	if !slices.Contains(textSettings, key) {
		if value != "true" && value != "false" {
			return Setting{}, fmt.Errorf("%s must be true or false, not %q", key, value)
		}
		s.Value = value == "true"
	}
	return s, nil
}

var sectionLine = regexp.MustCompile(`^\s*\[`)

// SetValue returns the config file's text with the setting changed, and everything else, comments
// included, as it was. It refuses if agls couldn't use the result.
func SetValue(text string, s Setting) (string, error) {
	var before map[string]any
	if _, err := toml.Decode(text, &before); err != nil {
		return "", err
	}

	header := regexp.MustCompile(`(?i)^\s*\[\s*` + s.Section + `\s*\]\s*(#.*)?$`)
	set := regexp.MustCompile(`(?i)^(\s*` + s.Key + `\s*=\s*)("[^"\\]*"|'[^']*'|[^\s#"']+)(\s*(#.*)?)$`)
	example := regexp.MustCompile(`^#` + s.Key + `\s*=`)

	lines := strings.Split(text, "\n")
	start, setAt, exampleAt := slices.IndexFunc(lines, header.MatchString), -1, -1
	if start >= 0 {
		for i := start + 1; i < len(lines) && !sectionLine.MatchString(lines[i]); i++ {
			switch {
			case setAt < 0 && set.MatchString(lines[i]):
				setAt = i
			case exampleAt < 0 && example.MatchString(lines[i]):
				exampleAt = i
			}
		}
	}
	switch {
	case setAt >= 0:
		m := set.FindStringSubmatch(lines[setAt])
		lines[setAt] = m[1] + s.literal() + m[3]
	case exampleAt >= 0:
		lines[exampleAt] = s.Line()
	case start >= 0:
		lines = slices.Insert(lines, start+1, s.Line())
	default:
		text = strings.TrimRight(text, "\n")
		if text != "" {
			text += "\n\n"
		}
		lines = []string{text + "[" + s.Section + "]", s.Line(), ""}
	}
	edited := strings.Join(lines, "\n")

	// The lines above are found without parsing TOML, so check that only this setting changed.
	var after map[string]any
	if _, err := toml.Decode(edited, &after); err != nil {
		return "", errByHand
	}
	take(before, s)
	if got := take(after, s); got != s.Value || !reflect.DeepEqual(before, after) {
		return "", errByHand
	}
	_, problems := parse(edited)
	for _, p := range problems {
		if p.Fatal {
			return "", errors.New(p.Text)
		}
	}
	return edited, nil
}

// take removes the setting from a decoded file, and its section if that leaves it empty, and
// returns its value. Like the decoder, it ignores case.
func take(file map[string]any, s Setting) any {
	for name, v := range file {
		section, ok := v.(map[string]any)
		if !ok || !strings.EqualFold(name, s.Section) {
			continue
		}
		var value any
		for key, v := range section {
			if strings.EqualFold(key, s.Key) {
				value = v
				delete(section, key)
				break
			}
		}
		if len(section) == 0 {
			delete(file, name)
		}
		return value
	}
	return nil
}
