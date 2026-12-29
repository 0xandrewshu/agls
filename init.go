package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	_ "embed" // for exampleConfig

	"agls/internal/config"

	"github.com/BurntSushi/toml"

	"agls/internal/cli"
)

// exampleConfig is what `agls init` starts from. It has every setting.
//
//go:embed docs/config.toml.example
var exampleConfig string

const (
	initSyntax = "agls init"
	initHelp   = `Create the config file, ~/.config/agls/config.toml, from a commented example.

It asks whether you have other machines, and whether Claude may summarize your agents'
conversations. Enter means no, and so does running it without a terminal. It never changes a
config file that's already there.`

	// The example's introduction ends where its first section starts, and the
	// update channels, which most users don't need, are its last section.
	firstSection  = "# --- General ---"
	updateSection = "# --- Updates ---"

	initIntro = `# agls settings, from "agls init" or "agls config". The values are the defaults,
# except for what you chose there, and the lines starting with "#" and no space
# are examples to uncomment. A misspelled or misplaced setting is a warning, and
# agls then ignores the whole file and asks no other machines.

`
)

// initAnswers are the answers to init's questions.
type initAnswers struct {
	remote, ai bool
}

// initConfig is `agls init`.
func initConfig(args []string, stdout, stderr io.Writer) error {
	if err := noArgs("init", initHelp, args, stderr); err != nil {
		return err
	}
	dir, err := config.ConfigDir()
	if err != nil {
		return err
	}
	var answers io.Reader // nil: don't ask, as nobody would answer
	if cli.IsTerminal(os.Stdin) {
		answers = os.Stdin
	}
	return createConfig(dir, answers, stdout, stderr)
}

func createConfig(dir string, in io.Reader, stdout, stderr io.Writer) error {
	file := filepath.Join(dir, "config.toml")
	shown := cli.Dash(cli.ShortPath(file, cli.UserHome()))
	exists := fmt.Errorf("%s already exists, so nothing was changed", shown)
	// Before the questions, and Lstat as a broken link is somebody's file too.
	if _, err := os.Lstat(file); err == nil {
		return exists
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	var answers initAnswers
	if in == nil {
		_, _ = fmt.Fprintln(stdout, "Not run in a terminal, so using the defaults without asking.")
	} else {
		var err error
		if answers, err = askInit(in, stdout); err != nil {
			return err
		}
	}
	text, err := newConfig(answers)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// O_EXCL, in case one appeared during the questions.
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: agls's own config file
	if errors.Is(err, fs.ErrExist) {
		return exists
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}

	warnOldConfig(dir, stderr)
	if answers.ai {
		warnNoClaude(stderr)
	}
	_, err = io.WriteString(stdout, initResult(shown, answers))
	return err
}

// warnOldConfig is for when a config.toml has just been created.
func warnOldConfig(dir string, stderr io.Writer) {
	if _, err := os.Stat(filepath.Join(dir, "config.json")); err == nil {
		_, _ = fmt.Fprintln(stderr, "agls: warning: the config.json there is from an older agls and isn't read; move its settings to config.toml")
	}
}

// warnNoClaude is for when AI summaries have just been turned on.
func warnNoClaude(stderr io.Writer) {
	if _, err := exec.LookPath("claude"); err != nil {
		_, _ = fmt.Fprintln(stderr, "agls: warning: summaries need the claude command, which isn't installed")
	}
}

func askInit(in io.Reader, out io.Writer) (a initAnswers, err error) {
	lines := bufio.NewReader(in)
	if a.remote, err = askYesNo(lines, out, "Do you have remote machines that run agents?"); err != nil {
		return a, err
	}
	_, _ = fmt.Fprint(out, "\n\"agls summary\" can have Claude write what each agent is doing and needs from you. That sends\n"+
		"excerpts of your agents' conversations, their scheduled prompts and their plan links, which\n"+
		"can hold secrets, to Anthropic, and uses your\n"+
		"claude login and quota. Codex currently can't write the summaries.\n")
	a.ai, err = askYesNo(lines, out, "Would you like to use Claude to perform AI summaries of traces?")
	return a, err
}

// askYesNo asks until it can tell the answer. An empty one, or the end of the
// input, is no.
func askYesNo(in *bufio.Reader, out io.Writer, question string) (bool, error) {
	for {
		if _, err := fmt.Fprint(out, question+" [y/N] "); err != nil {
			return false, err
		}
		line, err := in.ReadString('\n')
		ended := errors.Is(err, io.EOF)
		if err != nil && !ended {
			return false, err
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes":
			return true, nil
		case "", "n", "no":
			return false, nil
		}
		if ended {
			return false, nil
		}
		_, _ = fmt.Fprintln(out, "Please answer y or n.")
	}
}

// newConfig is the example without its update channels, and with the answers.
func newConfig(a initAnswers) (string, error) {
	start, end := strings.Index(exampleConfig, firstSection), strings.Index(exampleConfig, updateSection)
	if start < 0 || end < start {
		return "", errors.New("the example config lacks a section") // a test checks that it doesn't
	}
	text := initIntro + strings.TrimRight(exampleConfig[start:end], "\n") + "\n"
	if a.ai {
		text = strings.Replace(text, "\nenable_ai = false\n", "\nenable_ai = true\n", 1)
	}
	var c config.Config
	if _, err := toml.Decode(text, &c); err != nil {
		return "", err
	}
	if c.Summary.EnableAI != a.ai {
		return "", errors.New("the example config lacks a setting")
	}
	return text, nil
}

func initResult(file string, a initAnswers) string {
	summaries := "off"
	if a.ai {
		summaries = "on"
	}
	text := fmt.Sprintf("\nCreated %s\n  AI summaries: %s\n", file, summaries)
	if a.remote {
		text += `
To add your remote machines, give an AI agent this prompt:

  Read ` + file + `, whose comments explain each setting, and add my remote
  machines to it as [[hosts]]. Look for them in ~/.ssh/config, and ask me which ones to add.
  Then run "agls agents -H NAME" for each, to check that it works.

Each machine needs agls installed too, and SSH key login.
`
	}
	return text + "\nTo change a setting later, edit the file or run \"agls config KEY VALUE\".\n"
}
