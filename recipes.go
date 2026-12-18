package main

import (
	_ "embed" // for traceRecipes
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"
	"text/tabwriter"
)

// traceRecipes is both the doc and where `jq` gets its recipes: each
// `## "KEY" - DESCRIPTION` section holds one, in its ```jq block. It is written
// for a reader who has only the installed binary.
//
//go:embed docs/trace-recipes.md
var traceRecipes string

const recipesSyntax = "agls jq [-o,--output-as-jq KEY | -d,--describe KEY | -v,--verbose]"

const recipesHelp = "Usage: " + recipesSyntax + `

List the ready-made jq filters for "agls traces -k", by key.

  -o, --output-as-jq  print one filter's jq script and nothing else, such as to
                      change it and pass it to "agls traces -o"
  -d, --describe      print one filter's full description and script
  -v, --verbose       print every filter's full description and script`

type recipe struct {
	key, description string
	section          string // heading, explanation and script, as in the doc
	script           string
}

var recipeHeading = regexp.MustCompile(`(?m)^## "([a-z_]+)" - (.+)$`)

// parseRecipes splits the doc at its recipe headings.
func parseRecipes(doc string) []recipe {
	found := recipeHeading.FindAllStringSubmatchIndex(doc, -1)
	recipes := make([]recipe, len(found))
	for i, at := range found {
		end := len(doc)
		if i+1 < len(found) {
			end = found[i+1][0]
		}
		section := strings.TrimSpace(doc[at[0]:end]) + "\n"
		_, script, _ := strings.Cut(section, "```jq\n")
		script, _, _ = strings.Cut(script, "```")
		recipes[i] = recipe{key: doc[at[2]:at[3]], description: doc[at[4]:at[5]], section: section, script: script}
	}
	return recipes
}

func findRecipe(recipes []recipe, key string) (recipe, error) {
	keys := make([]string, len(recipes))
	for i, r := range recipes {
		if r.key == key {
			return r, nil
		}
		keys[i] = r.key
	}
	return recipe{}, fmt.Errorf("no filter %q; the keys are: %s", key, strings.Join(keys, ", "))
}

// jqRecipes is `agls jq`.
func jqRecipes(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls jq", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprintln(stderr, recipesHelp) }
	output := flags.String("output-as-jq", "", "print one filter's jq script only")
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
		r, err := findRecipe(recipes, *output)
		if err != nil {
			return err
		}
		_, err = io.WriteString(stdout, r.script)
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
	_, _ = fmt.Fprintln(tw, "KEY\tDESCRIPTION")
	for _, r := range recipes {
		_, _ = fmt.Fprintf(tw, "%s\t%s\n", r.key, r.description)
	}
	return tw.Flush()
}
