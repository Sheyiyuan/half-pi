package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/Sheyiyuan/half-pi/modules/half-pi-mind/internal/management"
)

func runWorkCLI(args []string, output io.Writer) error {
	const invocation = "work cancel --id <work-id> [--format text|json]"
	if len(args) == 0 || args[0] != "cancel" {
		return usage(invocation)
	}
	flags := flag.NewFlagSet("work cancel", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	id := flags.String("id", "", "Work ID")
	format := flags.String("format", "text", "output format (text or json)")
	if err := flags.Parse(args[1:]); err != nil {
		return usage("%v", err)
	}
	if flags.NArg() != 0 || *id == "" || (*format != "text" && *format != "json") {
		return usage(invocation)
	}
	params := management.WorkCancelParams{WorkID: *id}
	result, err := callManaged("work.cancel", params, func(s *management.Service, meta management.RequestMeta) (any, error) {
		return s.CancelWork(meta, params.WorkID)
	})
	if err != nil {
		return err
	}
	var cancelled management.WorkCancelResult
	if err := decodeResult(result, &cancelled); err != nil {
		return cliWrap("internal", 1, "decode work cancellation", err)
	}
	if *format == "json" {
		return writeJSONOK(output, cancelled)
	}
	state := string(cancelled.Status)
	if cancelled.ControlState != "" {
		state = string(cancelled.ControlState)
	}
	_, err = fmt.Fprintf(output, "%s %s\n", cancelled.WorkID, state)
	return err
}
