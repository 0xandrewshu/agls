package main

import (
	"reflect"
	"strings"
	"testing"
)

// -f takes field names, so help has to list every one.
func TestHelpListsEveryField(t *testing.T) {
	_, list, _ := strings.Cut(helpText, "Fields: ")
	list, _, _ = strings.Cut(list, ".\n")
	listed := map[string]bool{}
	for _, name := range strings.Split(list, ",") {
		listed[strings.TrimSpace(name)] = true
	}
	fields := reflect.TypeOf(Session{})
	for i := range fields.NumField() {
		name, _, _ := strings.Cut(fields.Field(i).Tag.Get("json"), ",")
		if !listed[name] {
			t.Errorf("help doesn't list the field %q", name)
		}
	}
}
