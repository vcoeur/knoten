package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/vcoeur/knoten/internal/access"
	"github.com/vcoeur/knoten/internal/exchange"
	"github.com/vcoeur/knoten/internal/server"
	"github.com/vcoeur/knoten/internal/store"
	"github.com/vcoeur/knoten/internal/web"
)

func (v *vault) entrance() *access.Access { return access.New(v.store, access.RecommendedCost) }

type serveDocument struct {
	URL              string           `json:"url"`
	Listen           string           `json:"listen"`
	LoginLink        *string          `json:"login_link"` // Nil if other computers can reach the server.
	LoginLinkExpires *exchange.Moment `json:"login_link_expires"`
	PasswordIsSet    bool             `json:"password_is_set"`
}

func (p *program) serveCommand() *cobra.Command {
	var options server.Options
	var maxUpload int
	const megabyte = 1 << 20
	command := forOwner(p.notesCommand("serve", "Offer the notes to a browser and to agents over HTTP, until Ctrl+C",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			if maxUpload < 1 {
				return result{}, usageError("--max-upload must be at least 1")
			}
			isEncrypted, err := store.IsEncrypted(v.path)
			if err != nil {
				return result{}, err
			}
			options.Store, options.Notes, options.Access = v.store, v.notes, v.entrance()
			options.Pages = web.Embedded()
			options.Database, options.Encrypted = v.path, isEncrypted
			options.MaxUpload, options.Log = int64(maxUpload)*megabyte, p.errors
			return v.serve(ctx, options)
		}))
	flags := command.Flags()
	flags.StringVar(&options.Listen, "listen", server.UsualAddress, "listen on this `ADDRESS`. Port 0 takes a free one")
	flags.StringVar(&options.PublicURL, "public-url", "", "the `URL` that browsers use, such as https://notes.example.org. Needed if other computers can reach the server")
	flags.StringVar(&options.TrustedProxy, "trusted-proxy", "", "the `ADDRESS` of the reverse proxy, or a range, whose X-Forwarded-For tells who sent a request")
	flags.IntVar(&maxUpload, "max-upload", server.UsualMaxUpload/megabyte, "the most `MEGABYTES` of one uploaded file")
	return command
}

// serve prints how to reach the server as soon as it listens, and ends when the command is stopped.
func (v *vault) serve(ctx context.Context, options server.Options) (result, error) {
	hasPassword, err := options.Access.HasPassword(ctx)
	if err != nil {
		return result{}, err
	}
	running, err := v.startServer(ctx, options)
	if err != nil {
		return result{}, err
	}
	document := serveDocument{URL: running.URL(), Listen: running.Address(), PasswordIsSet: hasPassword}
	text := fmt.Sprintf("knoten listens on %s\nIts address is %s\n", document.Listen, document.URL)
	if running.LoginLink != "" {
		expires := exchange.Moment(running.LoginLinkExpires)
		document.LoginLink, document.LoginLinkExpires = &running.LoginLink, &expires
		text += fmt.Sprintf("Open this link to log in. It works once, until %s:\n  %s\n", localTime(running.LoginLinkExpires), running.LoginLink)
	} else if !hasPassword {
		text += "NOBODY CAN LOG IN YET: set a password with `knoten password set`. Tokens of agents work\n"
	}
	if options.PublicURL != "" && options.TrustedProxy == "" && running.LoginLink == "" {
		text += "Without --trusted-proxy, all visitors share one count of wrong passwords, so a stranger can keep you from logging in\n"
	}
	if v.program.json {
		err = writeJSON(v.program.output, document)
	} else {
		_, err = io.WriteString(v.program.output, printable(text+"Ctrl+C ends this\n"))
	}
	if err != nil { // Nobody would learn of the link.
		stopped, stop := context.WithCancel(ctx)
		stop()
		running.Run(stopped)
		return result{}, fmt.Errorf("the address cannot be written: %w", err)
	}
	if err := v.runServer(ctx, running, false); err != nil {
		return result{}, err
	}
	return result{data: map[string]bool{"stopped": true}, text: "Stopped\n"}, nil
}

func (p *program) passwordCommand() *cobra.Command {
	return p.groupCommand("password", "The password with which the owner logs in to the server", p.passwordSetCommand(), p.passwordRemoveCommand())
}

func (p *program) passwordSetCommand() *cobra.Command {
	return forOwner(p.command("set", "Set or change the password, and end every session, login link and pairing code. It is asked for, or read from standard input",
		func(ctx context.Context, caller caller, _ []string) (result, error) {
			password, err := p.readNewPassword(ctx)
			if err != nil {
				return result{}, err
			}
			return p.withVault(ctx, caller, func(v *vault) (result, error) {
				if err := v.entrance().SetPassword(ctx, v.viewer, password); err != nil {
					return result{}, err
				}
				return result{data: map[string]bool{"set": true}, text: "The password is set. Every session has ended, and login links and pairing codes from before no longer work\n"}, nil
			})
		}))
}

func (p *program) passwordRemoveCommand() *cobra.Command {
	return forOwner(p.notesCommand("remove", "Remove the password, and end every session, login link and pairing code",
		func(ctx context.Context, v *vault, _ []string) (result, error) {
			wasSet, err := v.entrance().RemovePassword(ctx, v.viewer)
			if err != nil {
				return result{}, err
			}
			text := "The password is removed. "
			if !wasSet {
				text = "There was no password. "
			}
			text += "Every session has ended, and login links and pairing codes from before no longer work\n"
			return result{data: map[string]bool{"removed": wasSet}, text: text}, nil
		}))
}

// readNewPassword never takes it from an argument: other programs can see those, and shells keep them.
func (p *program) readNewPassword(ctx context.Context) (string, error) {
	if !isTerminal(p.input) {
		content, err := p.readInput(ctx, standardInput, access.MaxPasswordSize+2) // With the end of the line.
		if err != nil {
			return "", err
		}
		password := strings.TrimSuffix(strings.TrimSuffix(string(content), "\n"), "\r")
		if strings.ContainsAny(password, "\r\n") {
			return "", usageError("the password must be one line")
		}
		return password, nil
	}
	password, err := p.askSecretly(ctx, fmt.Sprintf("New password, at least %d characters: ", access.MinPasswordLength))
	if err != nil {
		return "", err
	}
	repeated, err := p.askSecretly(ctx, "The same again: ")
	if err != nil {
		return "", err
	}
	if repeated != password {
		return "", usageError("the two passwords are not the same, so nothing was changed")
	}
	return password, nil
}

// askSecretly reads a line from the terminal without showing it. If the command is stopped, the terminal shows texts again.
func (p *program) askSecretly(ctx context.Context, question string) (string, error) {
	terminal := int(p.input.(*os.File).Fd())
	before, err := term.GetState(terminal)
	if err != nil {
		return "", usageError("nothing can be asked for here without showing it. Give it on standard input: %w", err)
	}
	defer term.Restore(terminal, before)
	fmt.Fprint(p.errors, question)
	defer fmt.Fprintln(p.errors)
	password, err := stoppable(ctx, func() ([]byte, error) { return term.ReadPassword(terminal) })
	return string(password), err
}

func (p *program) tokenCommand() *cobra.Command {
	return p.groupCommand("token", "The tokens with which agents use the server", p.tokenCreateCommand(), p.tokenListCommand(), p.tokenRevokeCommand())
}

func (p *program) tokenCreateCommand() *cobra.Command {
	var level, expires optional
	command := forOwner(p.notesCommand("create NAME", "Make a token for an agent, and show it this one time",
		func(ctx context.Context, v *vault, arguments []string) (result, error) {
			if !level.isSet {
				return result{}, usageError("--access is needed: read, append or write")
			}
			allowed, err := parseAccess("--access", level.value)
			if err != nil {
				return result{}, err
			}
			end, err := parseEnd(expires)
			if err != nil {
				return result{}, err
			}
			token, secret, err := v.entrance().CreateToken(ctx, v.viewer, arguments[0], allowed, end)
			if err != nil {
				return result{}, err
			}
			return result{data: exchange.CreatedToken{Token: exchange.NewToken(token), Secret: secret},
				text: fmt.Sprintf("Token of %q, with %s access, %s:\n  %s\nIt is not shown again. Send it in the header `Authorization: Bearer TOKEN`\n",
					token.Name, token.Access, describeEnd(token.Expires), secret)}, nil
		}))
	// Here it is about the token, and not about who runs the command.
	command.Flags().Var(&level, "access", "what the agent may do. `ACCESS` is read, append or write")
	command.Flags().Var(&expires, "expires", "the last day of the token, as `DATE` such as 2027-01-31, or a time such as 2027-01-31T12:00:00Z")
	return command
}

// parseEnd returns the zero time if no end is given. A date means the end of that day here.
func parseEnd(expires optional) (time.Time, error) {
	if !expires.isSet {
		return time.Time{}, nil
	}
	if day, err := time.ParseInLocation(time.DateOnly, expires.value, time.Local); err == nil {
		return day.AddDate(0, 0, 1), nil
	}
	end, err := time.Parse(time.RFC3339, expires.value)
	if err != nil {
		return time.Time{}, usageError("--expires must be a date such as 2027-01-31, or a time such as 2027-01-31T12:00:00Z, not %q", expires.value)
	}
	return end, nil
}

func describeEnd(expires time.Time) string {
	if expires.IsZero() {
		return "without an end"
	}
	return "until " + localTime(expires)
}

func (p *program) tokenListCommand() *cobra.Command {
	return forOwner(p.notesCommand("list", "List the tokens, also revoked ones", func(ctx context.Context, v *vault, _ []string) (result, error) {
		tokens, err := v.entrance().Tokens(ctx, v.viewer)
		if err != nil {
			return result{}, err
		}
		var text strings.Builder
		for _, token := range tokens {
			fmt.Fprintf(&text, "%-20s  %-6s  %s\n", token.Name, token.Access, p.tokenState(token))
		}
		if len(tokens) == 0 {
			text.WriteString("There is no token.\n")
		}
		return result{data: exchange.ListOf(tokens, exchange.NewToken), text: text.String()}, nil
	}))
}

func (p *program) tokenState(token access.Token) string {
	state := describeEnd(token.Expires)
	switch {
	case !token.Revoked.IsZero():
		state = "REVOKED " + localTime(token.Revoked)
	case !token.Expires.IsZero() && !token.Expires.After(p.now()):
		state = "EXPIRED " + localTime(token.Expires)
	}
	if token.LastUsed.IsZero() {
		return state + ", never used"
	}
	return state + ", last used in the hour from " + localTime(token.LastUsed)
}

func (p *program) tokenRevokeCommand() *cobra.Command {
	return forOwner(p.notesCommand("revoke NAME", "Make a token useless for good", func(ctx context.Context, v *vault, arguments []string) (result, error) {
		token, err := v.entrance().RevokeToken(ctx, v.viewer, arguments[0])
		if err != nil {
			return result{}, err
		}
		return result{data: exchange.NewToken(token), text: fmt.Sprintf("The token of %q is revoked. Its name cannot be used again\n", token.Name)}, nil
	}))
}
