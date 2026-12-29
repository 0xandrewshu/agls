package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"agls/internal/cli"
	"agls/internal/config"
)

const (
	configSyntax = "agls config KEY VALUE"
	configHelp   = `Change one setting in the config file, ~/.config/agls/config.toml. If there is no file, it is
created first, with the defaults. The rest of the file, comments included, stays as it is.

  agls config enable_ai true         have Claude write what "agls summary" and "agls tui" show;
                                     this sends excerpts of conversations to Anthropic
  agls config always_all_hosts true  ask the other machines every time
  agls config default_command tui    what "agls" runs without arguments

KEY is any setting in the file, with or without its section (summary.enable_ai). To add
machines ([[hosts]]), edit the file.`
)

// configure is `agls config`.
func configure(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("agls config", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { _, _ = fmt.Fprintf(stderr, "Usage: %s\n\n%s\n", configSyntax, configHelp) }
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 2 {
		return errors.New("give a setting and its value, such as \"agls config enable_ai true\" (\"agls config -h\" says more)")
	}
	dir, err := config.ConfigDir()
	if err != nil {
		return err
	}
	return setConfig(dir, flags.Arg(0), flags.Arg(1), stdout, stderr)
}

func setConfig(dir, key, value string, stdout, stderr io.Writer) error {
	setting, err := config.ParseSetting(key, value)
	if err != nil {
		return err
	}
	file := filepath.Join(dir, "config.toml")
	shown := cli.Dash(cli.ShortPath(file, cli.UserHome()))

	data, err := os.ReadFile(file) //nolint:gosec // G304: agls's own config file
	text, created := string(data), errors.Is(err, fs.ErrNotExist)
	if created {
		// A broken link is somebody's file too.
		if _, err := os.Lstat(file); err == nil {
			return fmt.Errorf("%s is a link to a file that doesn't exist, so nothing was changed", shown)
		}
		text, err = newConfig(initAnswers{})
	}
	if err != nil {
		return err
	}
	if text, err = config.SetValue(text, setting); err != nil {
		return fmt.Errorf("%s wasn't changed: %s", shown, cli.Dash(err.Error()))
	}
	if err := replaceFile(file, text, created); err != nil {
		return err
	}

	if created {
		_, _ = fmt.Fprintln(stdout, "Created", shown)
		warnOldConfig(dir, stderr)
	}
	_, err = fmt.Fprintf(stdout, "Set %s under [%s] in %s\n", setting.Line(), setting.Section, shown)
	if setting.Key == "enable_ai" && setting.Value == true {
		_, _ = fmt.Fprint(stdout, "\n\"agls summary\" and \"agls tui\" now send excerpts of your agents' conversations, their scheduled\n"+
			"prompts and their plan links, which can hold secrets, to Anthropic. They use your claude login\n"+
			"and quota. To stop: agls config enable_ai false\n")
		warnNoClaude(stderr)
	}
	return err
}

// replaceFile writes the file in one step, so that a failure can't leave half of it. It keeps
// the permissions, and a link to a file elsewhere, such as in a dotfiles folder.
func replaceFile(file, text string, isNew bool) error {
	mode := fs.FileMode(0o600)
	if isNew {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return err
		}
	} else {
		var err error
		if file, err = filepath.EvalSymlinks(file); err != nil {
			return err
		}
		info, err := os.Stat(file)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(file), ".config.toml-*")
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Chmod(mode), f.Close()); err == nil {
		err = os.Rename(f.Name(), file)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
