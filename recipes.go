package main

import (
	_ "embed" // for traceRecipes
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"text/tabwriter"
)

// traceRecipes is both the doc and where `jq` gets its recipes: each
// `## "KEY" - DESCRIPTION` section holds one, in its ```jq block. Those after
// the "# Addons" heading are addons. It is written for a reader who has only the
// installed binary.
//
//go:embed docs/trace-recipes.md
var traceRecipes string

const recipesSyntax = "agls jq [-o,--output-as-jq KEY[,ADDON...] | -d,--describe KEY | -v,--verbose]"

const recipesHelp = "Usage: " + recipesSyntax + `

List the ready-made jq filters for "agls traces -k", by key: base filters, and
addons that can follow one.

  -o, --output-as-jq  print the jq script of a base filter, with any addons, and
                      nothing else, such as to change it and pass it to "agls
                      traces -o"
  -d, --describe      print one filter's full description and script
  -v, --verbose       print every filter's full description and script`

type recipe struct {
	key, description string
	addon            bool
	section          string // heading, explanation and script, as in the doc
	script           string
}

// formats reports whether the recipe turns records into text, so that no other
// can follow it.
func (r recipe) formats() bool { return strings.HasPrefix(r.key, "format_") }

// needsCount reports whether the key still has an N where a number goes.
func (r recipe) needsCount() bool { return strings.HasSuffix(r.key, "_N") }

// withCount fills in the number of a key such as "last_10".
func (r recipe) withCount(count string) (recipe, error) {
	n, err := strconv.Atoi(count)
	// Comparing the text too rejects other spellings, such as "+5" and "05".
	if err != nil || n < 1 || n > maxCount || strconv.Itoa(n) != count {
		return recipe{}, r.countError()
	}
	r.script = strings.Replace(r.script, exampleCount, count+" as $n\n", 1)
	r.section = strings.Replace(r.section, exampleCount, count+" as $n\n", 1)
	r.key = strings.TrimSuffix(r.key, "N") + count
	return r, nil
}

func (r recipe) countError() error {
	return fmt.Errorf("%s needs a whole number from 1 to %d for N, such as %s10", r.key, maxCount, strings.TrimSuffix(r.key, "N"))
}

func (r recipe) kind() string {
	if r.addon {
		return "addon"
	}
	return "base"
}

var recipeHeading = regexp.MustCompile(`(?m)^## "([a-zA-Z_]+)" - (.+)$`)

const (
	addonsHeading = "\n# Addons\n"
	// exampleCount is where a `_N` recipe's script in the doc holds its number.
	exampleCount = "10 as $n\n"
	maxCount     = 100
)

// parseRecipes splits the doc at its recipe headings.
func parseRecipes(doc string) []recipe {
	addons := strings.Index(doc, addonsHeading)
	found := recipeHeading.FindAllStringSubmatchIndex(doc, -1)
	recipes := make([]recipe, len(found))
	for i, at := range found {
		end := len(doc)
		if i+1 < len(found) {
			end = found[i+1][0]
		}
		// The last base filter ends where the addons' introduction starts.
		section, _, _ := strings.Cut(doc[at[0]:end], addonsHeading)
		section = strings.TrimSpace(section) + "\n"
		_, script, _ := strings.Cut(section, "```jq\n")
		script, _, _ = strings.Cut(script, "```")
		recipes[i] = recipe{
			key: doc[at[2]:at[3]], description: doc[at[4]:at[5]], addon: at[0] > addons,
			section: section, script: script,
		}
	}
	return recipes
}

// findRecipe returns the recipe with the key. For one that takes a number, the
// key is either "last_N" itself or has the number filled in.
func findRecipe(recipes []recipe, key string) (recipe, error) {
	keys := make([]string, len(recipes))
	for i, r := range recipes {
		if r.key == key {
			return r, nil
		}
		if count, ok := strings.CutPrefix(key, strings.TrimSuffix(r.key, "N")); ok && r.needsCount() {
			return r.withCount(count)
		}
		keys[i] = r.key
	}
	return recipe{}, fmt.Errorf("no filter %q; the keys are: %s", key, strings.Join(keys, ", "))
}

// chainScript returns one jq script for a base filter and its addons, such as
// "user,last_10". Each addon takes the list of what came before it.
func chainScript(recipes []recipe, chain string) (string, error) {
	var script string
	keys := strings.Split(chain, ",")
	for i, key := range keys {
		r, err := findRecipe(recipes, key)
		switch {
		case err != nil:
			return "", err
		case r.needsCount():
			return "", r.countError()
		case i == 0 && r.addon:
			return "", fmt.Errorf("%s is an addon; put a base filter before it, such as full_agents,%s", key, key)
		case i > 0 && !r.addon:
			return "", fmt.Errorf("%s is a base filter; only addons can follow the first key", key)
		case r.formats() && i < len(keys)-1:
			return "", fmt.Errorf("%s must come last, as it turns the records into text", key)
		case i == 0:
			script = r.script
		default:
			script = "[\n" + script + "]\n| " + r.script
		}
	}
	return script, nil
}

// jqRecipes is `agls jq`.
func jqRecipes(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls jq", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprintln(stderr, recipesHelp) }
	output := flags.String("output-as-jq", "", "print the jq script only")
	flags.StringVar(output, "o", "", "short for --output-as-jq")
	describe := flags.String("describe", "", "print one filter's description and script")
	flags.StringVar(describe, "d", "", "short for --describe")
	verbose := boolFlag(flags, "verbose", "v", "print every filter's description and script")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q; give a key with -o or -d", flags.Arg(0))
	}
	// Visit sees only the flags given, so `-o ""` is an unknown key rather than
	// no flag at all.
	given := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { given[f.Name[:1]] = true })
	if len(given) > 1 {
		return errors.New("use only one of --output-as-jq, --describe and --verbose")
	}

	recipes := parseRecipes(traceRecipes)
	switch {
	case given["o"]:
		script, err := chainScript(recipes, *output)
		if err != nil {
			return err
		}
		_, err = io.WriteString(stdout, script)
		return err
	case given["d"]:
		r, err := findRecipe(recipes, *describe)
		if err != nil {
			return err
		}
		_, err = io.WriteString(stdout, r.section)
		return err
	case *verbose:
		_, err := io.WriteString(stdout, traceRecipes)
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	// tabwriter buffers, so write errors surface from Flush.
	_, _ = fmt.Fprintln(tw, "TYPE\tKEY\tDESCRIPTION")
	for _, r := range recipes {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", r.kind(), r.key, r.description)
	}
	return tw.Flush()
}
