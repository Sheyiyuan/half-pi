package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/chzyer/readline"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/management"
	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/vault"
)

const maxCLISecretBytes = 1 << 20 // 1 MiB

func runSecretCLI(args []string, output, prompt io.Writer) error {
	return runSecretCLIWithInput(args, output, os.Stdin, prompt, isInteractiveTerminal(os.Stdin))
}

func runSecretCLIWithInput(args []string, output io.Writer, input io.Reader, prompt io.Writer, interactive bool) error {
	if len(args) == 0 {
		return usage("missing secret command (expected set|list|verify|remove)")
	}
	switch args[0] {
	case "set":
		return runSecretSet(args[1:], output, input, prompt, interactive)
	case "list":
		return runSecretList(args[1:], output)
	case "verify":
		return runSecretVerify(args[1:], output, input, prompt, interactive)
	case "remove":
		return runSecretRemove(args[1:], output, input, prompt, interactive)
	default:
		return usage("unknown secret command %q", args[0])
	}
}

func runSecretSet(args []string, output io.Writer, input io.Reader, prompt io.Writer, interactive bool) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usage("secret set requires a secret name")
	}
	name := args[0]
	fs := flag.NewFlagSet("secret set", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	kind := fs.String("kind", vault.KindEnv, "env|file")
	desc := fs.String("desc", "", "secret description")
	hands := fs.String("hands", "", "comma-separated allowed hand IDs")
	confirm := fs.Bool("confirm", true, "require human confirmation on use")
	format := fs.String("format", "text", "text|json")
	if err := fs.Parse(args[1:]); err != nil {
		return usage("%v", err)
	}
	if fs.NArg() != 0 {
		return usage("secret set does not accept extra positional arguments")
	}
	if *format != "text" && *format != "json" {
		return usage("unsupported format %q", *format)
	}
	if err := vault.ValidateName(name); err != nil {
		return &cliError{code: "invalid_argument", exit: 3, msg: err.Error()}
	}
	if err := vault.ValidateKind(*kind); err != nil {
		return &cliError{code: "invalid_argument", exit: 3, msg: err.Error()}
	}
	allowedHands, err := parseCommaList(*hands)
	if err != nil {
		return &cliError{code: "invalid_argument", exit: 3, msg: err.Error()}
	}

	rawValue, err := readSecretInput(input, prompt, interactive, fmt.Sprintf("Enter secret value for %q: ", name))
	if err != nil {
		return err
	}
	defer vault.ZeroBytes(rawValue)
	if len(rawValue) == 0 {
		return &cliError{code: "invalid_argument", exit: 3, msg: "secret value must not be empty"}
	}

	requireConfirm := *confirm
	params := management.SecretSetParams{
		Name:           name,
		Description:    *desc,
		Kind:           *kind,
		Value:          string(rawValue),
		AllowedHands:   allowedHands,
		RequireConfirm: &requireConfirm,
	}
	result, err := callManaged("secret.set", params, func(svc *management.Service, meta management.RequestMeta) (any, error) {
		return svc.SetSecret(meta, params)
	})
	if err != nil {
		return err
	}
	var saved vault.SecretMeta
	if err := decodeResult(result, &saved); err != nil {
		return cliWrap("internal", 1, "decode secret metadata", err)
	}
	if *format == "json" {
		return writeJSONOK(output, saved)
	}
	fmt.Fprintf(output, "secret %q saved (id=%s kind=%s version=%d confirm=%v)\n",
		saved.Name, saved.ID, saved.Kind, saved.Version, saved.RequireConfirm)
	return nil
}

func runSecretList(args []string, output io.Writer) error {
	fs := flag.NewFlagSet("secret list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	format := fs.String("format", "table", "table|json")
	if err := fs.Parse(args); err != nil {
		return usage("%v", err)
	}
	if fs.NArg() != 0 {
		return usage("secret list does not accept positional arguments")
	}
	if *format != "table" && *format != "json" {
		return usage("unsupported format %q", *format)
	}
	result, err := callManaged("secret.list", map[string]any{}, func(svc *management.Service, meta management.RequestMeta) (any, error) {
		return svc.ListSecrets()
	})
	if err != nil {
		return err
	}
	var secrets []vault.SecretMeta
	if err := decodeResult(result, &secrets); err != nil {
		return cliWrap("internal", 1, "decode secret list", err)
	}
	if *format == "json" {
		return writeJSONOK(output, secrets)
	}
	writeSecretTable(output, secrets)
	return nil
}

func runSecretVerify(args []string, output io.Writer, input io.Reader, prompt io.Writer, interactive bool) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usage("secret verify requires a secret name")
	}
	name := args[0]
	fs := flag.NewFlagSet("secret verify", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	format := fs.String("format", "text", "text|json")
	if err := fs.Parse(args[1:]); err != nil {
		return usage("%v", err)
	}
	if fs.NArg() != 0 {
		return usage("secret verify does not accept extra positional arguments")
	}
	if *format != "text" && *format != "json" {
		return usage("unsupported format %q", *format)
	}
	if err := vault.ValidateName(name); err != nil {
		return &cliError{code: "invalid_argument", exit: 3, msg: err.Error()}
	}

	candidate, err := readSecretInput(input, prompt, interactive, fmt.Sprintf("Enter candidate value for %q: ", name))
	if err != nil {
		return err
	}
	defer vault.ZeroBytes(candidate)

	params := management.SecretVerifyParams{Name: name, Candidate: string(candidate)}
	result, err := callManaged("secret.verify", params, func(svc *management.Service, meta management.RequestMeta) (any, error) {
		return svc.VerifySecret(meta, name, candidate)
	})
	if err != nil {
		return err
	}
	var verified management.SecretVerifyResult
	if err := decodeResult(result, &verified); err != nil {
		return cliWrap("internal", 1, "decode secret verify result", err)
	}
	if *format == "json" {
		return writeJSONOK(output, verified)
	}
	if verified.Matched {
		fmt.Fprintln(output, "matched")
	} else {
		fmt.Fprintln(output, "unmatched")
	}
	return nil
}

func runSecretRemove(args []string, output io.Writer, input io.Reader, prompt io.Writer, interactive bool) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usage("secret remove requires a secret name")
	}
	name := args[0]
	fs := flag.NewFlagSet("secret remove", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	yes := fs.Bool("yes", false, "confirm removal")
	format := fs.String("format", "text", "text|json")
	if err := fs.Parse(args[1:]); err != nil {
		return usage("%v", err)
	}
	if fs.NArg() != 0 {
		return usage("secret remove does not accept extra positional arguments")
	}
	if *format != "text" && *format != "json" {
		return usage("unsupported format %q", *format)
	}
	if err := vault.ValidateName(name); err != nil {
		return &cliError{code: "invalid_argument", exit: 3, msg: err.Error()}
	}
	if !*yes {
		if !interactive {
			return usage("secret remove requires --yes outside an interactive terminal")
		}
		if err := confirmSecretRemoval(input, prompt, name); err != nil {
			return err
		}
	}

	params := management.SecretRemoveParams{Name: name}
	result, err := callManaged("secret.remove", params, func(svc *management.Service, meta management.RequestMeta) (any, error) {
		return svc.RemoveSecret(meta, name)
	})
	if err != nil {
		return err
	}
	var removed management.SecretRemoveResult
	if err := decodeResult(result, &removed); err != nil {
		return cliWrap("internal", 1, "decode secret remove result", err)
	}
	if *format == "json" {
		return writeJSONOK(output, removed)
	}
	fmt.Fprintf(output, "secret %q removed\n", removed.Name)
	return nil
}

func readSecretInput(input io.Reader, prompt io.Writer, interactive bool, promptText string) ([]byte, error) {
	if interactive {
		if prompt != nil {
			fmt.Fprint(prompt, promptText)
		}
		if file, ok := input.(*os.File); ok && isInteractiveTerminal(file) {
			raw, err := readline.ReadPassword(int(file.Fd()))
			if prompt != nil {
				fmt.Fprintln(prompt)
			}
			if err != nil {
				return nil, cliWrap("invalid_argument", 3, "read secret from terminal", err)
			}
			return raw, nil
		}
		line, err := bufio.NewReader(input).ReadString('\n')
		if prompt != nil {
			fmt.Fprintln(prompt)
		}
		if err != nil && err != io.EOF {
			return nil, cliWrap("invalid_argument", 3, "read secret", err)
		}
		line = strings.TrimRight(line, "\r\n")
		return []byte(line), nil
	}

	raw, err := io.ReadAll(io.LimitReader(input, maxCLISecretBytes+1))
	if err != nil {
		return nil, cliWrap("invalid_argument", 3, "read secret from stdin", err)
	}
	if len(raw) > maxCLISecretBytes {
		vault.ZeroBytes(raw)
		return nil, &cliError{code: "invalid_argument", exit: 3, msg: "secret value exceeds maximum allowed size (1 MiB)"}
	}
	return raw, nil
}

func confirmSecretRemoval(input io.Reader, prompt io.Writer, name string) error {
	fmt.Fprintf(prompt, "Remove secret %q? [y/N] ", name)
	answer, err := bufio.NewReader(input).ReadString('\n')
	if err != nil && len(answer) == 0 {
		return usage("could not read removal confirmation: %v", err)
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return nil
	default:
		return usage("removal cancelled")
	}
}

func parseCommaList(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item == "" {
			return nil, fmt.Errorf("comma-separated list must not contain empty values")
		}
		out = append(out, item)
	}
	return out, nil
}

func writeSecretTable(w io.Writer, secrets []vault.SecretMeta) {
	if len(secrets) == 0 {
		fmt.Fprintln(w, "No vault secrets.")
		return
	}
	fmt.Fprintln(w, "name                 kind  ver  confirm  hands           description")
	for _, secret := range secrets {
		hands := "*"
		if len(secret.AllowedHands) > 0 {
			hands = strings.Join(secret.AllowedHands, ",")
		}
		fmt.Fprintf(w, "%-20s %-5s %-4d %-8v %-15s %s\n",
			secret.Name, secret.Kind, secret.Version, secret.RequireConfirm, hands, secret.Description)
	}
}
