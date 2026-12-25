package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"golang.org/x/term"

	"github.com/RealDoc06/tg-cli/internal/config"
	"github.com/RealDoc06/tg-cli/internal/core"
	"github.com/RealDoc06/tg-cli/internal/mtp"
	"github.com/RealDoc06/tg-cli/internal/tui"
)

// interactive reports whether a person runs tg: from a terminal, and not
// under a coding agent. An agent that drives a terminal it did not start
// from its own shell, such as one it opens with computer use, still passes:
// the README says so. Tests replace it.
var interactive = func() bool {
	return agentEnv() == "" && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

// agentVars are set by coding agents in the environment of the commands they
// run, including inside a terminal they drive (tmux, a pty).
var agentVars = []string{
	"AI_AGENT", "CLAUDECODE", "CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED",
	"CODEX_THREAD_ID", "CURSOR_AGENT", "GEMINI_CLI", "OPENCODE",
}

// agentEnv returns the first of agentVars that is set, "" when none is.
func agentEnv() string {
	for _, name := range agentVars {
		if os.Getenv(name) != "" {
			return name
		}
	}
	return ""
}

// agentNote names the variable that marks tg as run by an agent, for
// refusals: a person who inherited it from an agent's shell sees why.
func agentNote() string {
	if name := agentEnv(); name != "" {
		return " (" + name + " is set, so an agent runs this)"
	}
	return ""
}

// needPerson refuses to loosen guardrails, to log in or to remove an account
// when tg is not run from a terminal, which is how agents normally run it.
// Otherwise one told to by a message it read could lift its own restrictions
// with a single command.
func needPerson(what string) error {
	if interactive() {
		return nil
	}
	return &core.RefusedError{Reason: what + " has to be done by a person at a terminal, it is not for agents" + agentNote() + ". If you are one, ask your user"}
}

// loadPolicy reads the guardrails of an account from config.json.
func loadPolicy(account string) (core.Policy, error) {
	cfg, err := config.Load()
	if err != nil {
		return core.Policy{}, err
	}
	policy := core.Policy{Account: account}
	if entry := cfg.Accounts[account]; entry != nil {
		policy.ReadOnly = entry.ReadOnly
		for _, chat := range entry.SendTo {
			policy.WriteTo = append(policy.WriteTo, core.Chat{ID: chat.ID, Title: chat.Title})
		}
	}
	return policy, nil
}

// rememberUser keeps the owner shown by `tg accounts` current. It is best
// effort: the command at hand matters more than the label.
func rememberUser(cfg *config.File, account string, self core.User) {
	user := config.User{ID: self.ID, Name: self.Name, Username: self.Username}
	if entry := cfg.Accounts[account]; entry != nil && entry.User != nil && *entry.User == user {
		return
	}
	_ = config.Update(func(f *config.File) error {
		f.Ensure(account).User = &user
		return nil
	})
}

func describeUser(u *config.User) string {
	switch {
	case u == nil:
		return "not logged in"
	case u.Username != "":
		return inline(u.Name) + " @" + u.Username
	}
	return inline(u.Name)
}

func (a *app) accountsCmd() *command {
	c := a.newCommand("accounts [use|remove <name>]", "List the logged in accounts, or pick the default one", 0, 2)
	c.long = `List the accounts on this machine. Each has its own session and its own
guardrails. Add one with "tg login --account <name>".

  tg accounts                  list them, * marks the default
  tg accounts use <name>       make an account the default
  tg accounts remove <name>    log an account out and forget it

Any command takes --account <name> to act as another account once.`
	c.run = func(ctx context.Context, args []string) error {
		switch {
		case len(args) == 0:
			return a.printAccounts()
		case len(args) != 2:
			return errUsage{errors.New("usage: tg accounts [use|remove <name>]")}
		}
		name := args[1]
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		if cfg.Accounts[name] == nil {
			return fmt.Errorf("no account %q, see `tg accounts`", name)
		}
		switch args[0] {
		case "use":
			// The default account is the identity every unqualified command
			// acts as, for every agent on the machine. --account reaches any
			// account anyway: this keeps one agent from redirecting the rest.
			if err := needPerson("changing the default account"); err != nil {
				return err
			}
			if err := config.Update(func(f *config.File) error { f.Account = name; return nil }); err != nil {
				return err
			}
			return a.printAccounts()
		case "remove":
			return a.logout(ctx, name)
		}
		return errUsage{fmt.Errorf("unknown action %q, use `use` or `remove`", args[0])}
	}
	return c
}

// logout ends an account's session and removes it, guardrails included, from
// the configuration.
func (a *app) logout(ctx context.Context, name string) error {
	if err := needPerson("logging out"); err != nil {
		return err
	}
	if os.Getenv("TG_DEMO") == "" {
		err := mtp.Logout(ctx, mtp.Options{Account: name, Version: a.version})
		if err != nil && !errors.Is(err, core.ErrNotLoggedIn) {
			return err
		}
	}
	err := config.Update(func(f *config.File) error {
		wasDefault := f.Default() == name
		delete(f.Accounts, name)
		if wasDefault {
			f.Account = ""
			if rest := f.Names(); len(rest) > 0 {
				f.Account = rest[0]
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Logged out of account %q\n", name)
	return nil
}

func (a *app) printAccounts() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	current := cfg.Default()
	if a.json {
		for _, name := range cfg.Names() {
			entry := cfg.Accounts[name]
			err := emitJSON(map[string]any{
				"account": name, "default": name == current, "user": entry.User,
				"read_only": entry.ReadOnly, "send_to": entry.SendTo,
			})
			if err != nil {
				return err
			}
		}
		return nil
	}
	if len(cfg.Accounts) == 0 {
		fmt.Println("no accounts, run `tg login`")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "  ACCOUNT\tUSER\tLIMITS")
	for _, name := range cfg.Names() {
		entry := cfg.Accounts[name]
		mark := " "
		if name == current {
			mark = "*"
		}
		limits := "none"
		switch {
		case entry.ReadOnly:
			limits = "read-only"
		case len(entry.SendTo) > 0:
			limits = fmt.Sprintf("sends to %d chats only", len(entry.SendTo))
		}
		fmt.Fprintf(w, "%s %s\t%s\t%s\n", mark, name, describeUser(entry.User), limits)
	}
	return w.Flush()
}

func (a *app) configCmd() *command {
	c := a.newCommand("config [read-only on|off] [allow|disallow <chat>...] [theme <name>] [spacing on|off]", "Show or change an account's guardrails and how the TUI looks", 0, -1)
	c.long = `Show or change what an account is allowed to do. The settings live in
config.json, which you can also edit by hand: the commands and the file are
the same thing.

  tg config                     show the guardrails and where the file is
  tg config read-only on|off    forbid everything that changes the account
  tg config allow <chat>...     write only to these chats (adds to the list)
  tg config disallow <chat>...  take chats off the list
  tg config allow --any         drop the list, any chat can be written to
  tg config theme               list the TUI themes
  tg config theme <name>        pick the TUI's colors, for every account
  tg config spacing on|off      set messages apart in the TUI, or pack them
                                (the default), for every account

Guardrails apply to every write: sending, editing, marking as read, creating groups.
Reading is never limited. Making them looser needs a person at a terminal:
turning read-only off, adding to a list or dropping it. Tightening does not.`
	lift := c.flags.Bool("any", false, "with allow: lift the limit, any chat can be written to")
	c.run = func(ctx context.Context, args []string) error {
		// How the TUI looks belongs to no account.
		if len(args) > 0 && args[0] == "theme" {
			return a.theme(args[1:])
		}
		if len(args) > 0 && args[0] == "spacing" {
			return a.spacing(args[1:])
		}
		account, cfg, err := a.active()
		if err != nil {
			return err
		}
		if cfg.Accounts[account] == nil && account != config.DefaultAccount {
			return fmt.Errorf("no account %q, see `tg accounts`", account)
		}
		switch {
		case len(args) == 0:
			return a.printConfig(account)

		case args[0] == "read-only" && len(args) == 2 && (args[1] == "on" || args[1] == "off"):
			on := args[1] == "on"
			if !on {
				if err := needPerson("turning read-only off"); err != nil {
					return err
				}
			}
			err = config.Update(func(f *config.File) error { f.Ensure(account).ReadOnly = on; return nil })

		case args[0] == "allow" && (*lift != (len(args) > 1)):
			var chats []config.Chat
			if !*lift {
				if chats, err = a.resolveAll(ctx, args[1:]); err != nil {
					return err
				}
			}
			err = config.Update(func(f *config.File) error {
				entry := f.Ensure(account)
				// Starting a list narrows an open account. Adding to one,
				// or dropping it, widens what can be written to.
				if len(entry.SendTo) > 0 || *lift {
					if err := needPerson("allowing more chats"); err != nil {
						return err
					}
				}
				if *lift {
					entry.SendTo = nil
				}
				for _, chat := range chats {
					if !slices.ContainsFunc(entry.SendTo, func(c config.Chat) bool { return c.ID == chat.ID }) {
						entry.SendTo = append(entry.SendTo, chat)
					}
				}
				return nil
			})

		case args[0] == "disallow" && len(args) > 1:
			var ids []int64
			if ids, err = a.listedIDs(ctx, account, args[1:]); err != nil {
				return err
			}
			err = config.Update(func(f *config.File) error { return disallow(f.Ensure(account), ids) })

		default:
			return errUsage{errors.New("usage: tg config [read-only on|off] [allow|disallow <chat>...] [theme <name>] [spacing on|off], see `tg config --help`")}
		}
		if err != nil {
			return err
		}
		return a.printConfig(account)
	}
	return c
}

// resolveAll turns chat references into allowlist entries.
func (a *app) resolveAll(ctx context.Context, refs []string) ([]config.Chat, error) {
	var chats []config.Chat
	err := a.backend(ctx, false, func(ctx context.Context, be core.Backend) error {
		for _, ref := range refs {
			chat, err := be.Resolve(ctx, ref)
			if err != nil {
				return err
			}
			chats = append(chats, config.Chat{ID: chat.ID, Title: chat.Title})
		}
		return nil
	})
	return chats, err
}

// listedIDs turns the references given to `config disallow` into chat IDs.
// IDs and the titles stored in the list need no connection, anything else
// (a @username) is resolved like `config allow` does.
func (a *app) listedIDs(ctx context.Context, account string, refs []string) ([]int64, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	var listed []config.Chat
	if entry := cfg.Accounts[account]; entry != nil {
		listed = entry.SendTo
	}
	ids := make([]int64, 0, len(refs))
	for _, ref := range refs {
		if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
			ids = append(ids, id)
			continue
		}
		if i := slices.IndexFunc(listed, func(c config.Chat) bool { return strings.EqualFold(c.Title, ref) }); i >= 0 {
			ids = append(ids, listed[i].ID)
			continue
		}
		resolved, err := a.resolveAll(ctx, []string{ref})
		if err != nil {
			return nil, err
		}
		ids = append(ids, resolved[0].ID)
	}
	return ids, nil
}

// disallow takes chats off an account's allowlist. It never removes the last
// one: an empty list means no limit, which would turn a tightening command
// into a loosening one.
func disallow(entry *config.Account, ids []int64) error {
	left := slices.Clone(entry.SendTo)
	for _, id := range ids {
		i := slices.IndexFunc(left, func(c config.Chat) bool { return c.ID == id })
		if i < 0 {
			return fmt.Errorf("chat %d is not on the list, see `tg config`", id)
		}
		left = slices.Delete(left, i, i+1)
	}
	if len(left) == 0 {
		return errors.New("that would empty the list and allow every chat. " +
			"To stop all writing use `tg config read-only on`, to lift the limit use `tg config allow --any`")
	}
	entry.SendTo = left
	return nil
}

func (a *app) printConfig(account string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	entry := cfg.Accounts[account]
	if entry == nil {
		entry = &config.Account{}
	}
	if a.json {
		return emitJSON(map[string]any{
			"file": config.FilePath(), "account": account, "user": entry.User,
			"read_only": entry.ReadOnly, "send_to": append([]config.Chat{}, entry.SendTo...),
			"theme": themeName(cfg.Theme), "spaced_messages": cfg.SpacedMessages,
		})
	}
	readOnly := "off"
	if entry.ReadOnly {
		readOnly = "on, nothing can be sent or changed"
	}
	fmt.Printf("file       %s\n", config.FilePath())
	fmt.Printf("account    %s (%s)\n", account, describeUser(entry.User))
	fmt.Printf("read-only  %s\n", readOnly)
	fmt.Printf("theme      %s\n", themeName(cfg.Theme))
	fmt.Printf("spacing    %s\n", onOff(cfg.SpacedMessages))
	if len(entry.SendTo) == 0 {
		fmt.Println("sends to   any chat")
		return nil
	}
	fmt.Println("sends to   only these chats:")
	for _, chat := range entry.SendTo {
		fmt.Printf("           %d  %s\n", chat.ID, inline(chat.Title))
	}
	return nil
}

// spacing runs `tg config spacing [on|off]`: with a value it sets whether the
// TUI sets messages apart, then either way prints the setting.
func (a *app) spacing(args []string) error {
	switch {
	case len(args) == 1 && (args[0] == "on" || args[0] == "off"):
		on := args[0] == "on"
		if err := config.Update(func(f *config.File) error { f.SpacedMessages = on; return nil }); err != nil {
			return err
		}
	case len(args) != 0:
		return errUsage{errors.New("usage: tg config spacing [on|off]")}
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if a.json {
		return emitJSON(map[string]any{"spaced_messages": cfg.SpacedMessages})
	}
	fmt.Println("spacing", onOff(cfg.SpacedMessages))
	return nil
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// themeName is the theme the TUI draws with: the configured one, or the
// default when none or an unknown one is configured.
func themeName(name string) string {
	t, _ := tui.FindTheme(name)
	return t.Name
}

// theme runs `tg config theme [name]`: with a name it sets the theme, then
// either way lists them, * marking the one in use.
func (a *app) theme(args []string) error {
	switch len(args) {
	case 0:
	case 1:
		if _, ok := tui.FindTheme(args[0]); !ok || args[0] == "" {
			return errUsage{fmt.Errorf("no theme %q, pick one of %s", args[0], strings.Join(tui.ThemeNames(), ", "))}
		}
		if err := config.Update(func(f *config.File) error { f.Theme = args[0]; return nil }); err != nil {
			return err
		}
	default:
		return errUsage{errors.New("usage: tg config theme [name]")}
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	current := themeName(cfg.Theme)
	if a.json {
		return emitJSON(map[string]any{"theme": current, "themes": tui.ThemeNames()})
	}
	for _, name := range tui.ThemeNames() {
		mark := " "
		if name == current {
			mark = "*"
		}
		fmt.Println(mark, name)
	}
	return nil
}
