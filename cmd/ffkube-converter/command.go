package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Toastyice/ffkube/internal/convert"
)

// runCommand does one of the two steps for ffmpeg arguments of a user.
func runCommand(step string, args []string) int {
	fs := flag.NewFlagSet("ffkube-converter "+step, flag.ContinueOnError)
	cmd := convert.Command{Inputs: map[string]string{}}
	fs.StringVar(&cmd.Scratch, "scratch", "", "local `folder` for the files, the same for both steps")
	fs.StringVar(&cmd.Output, "output", "", "output `folder`")
	fs.StringVar(&cmd.Staging, "staging", "", "`folder` for finished files that are not published yet")
	fs.StringVar(&cmd.ID, "id", "", "`name` of this request; a retry needs the same one")
	addr := fs.String("progress-addr", "", "serve progress as JSON on this `address`")
	reportFile := fs.String("report-file", "", "write the result or error to this `file`")
	conv := &convert.Converter{Log: slog.New(slog.NewTextHandler(os.Stderr, nil))}
	if step == "run" {
		fs.StringVar(&conv.FFmpeg, "ffmpeg", "ffmpeg", "ffmpeg `program`")
		fs.Int64Var(&conv.ScratchLimit, "scratch-limit", 0, "stop if --scratch gets more than this many `bytes`; 0 means no limit")
		fs.Func("input", "`NAME=FILE`: ffmpeg finds FILE as NAME in the folder \"in\" of --scratch; can be repeated", func(s string) error {
			name, file, ok := strings.Cut(s, "=")
			if !ok || file == "" || name != filepath.Base(name) || !filepath.IsLocal(name) || name == "." {
				return errors.New("it must look like NAME=FILE")
			}
			cmd.Inputs[name] = file
			return nil
		})
	}
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return convert.ExitUsage
	}
	cmd.Args = fs.Args()
	switch {
	case cmd.Scratch == "", cmd.Output == "", cmd.Staging == "":
		fmt.Fprintln(os.Stderr, "error: --scratch, --output and --staging are required")
		return convert.ExitUsage
	case (step == "run") != (len(cmd.Args) > 0):
		fmt.Fprintln(os.Stderr, "error: only \"run\" takes arguments for ffmpeg, and needs them")
		return convert.ExitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	status := &progressStatus{log: conv.Log}
	conv.Progress = status.set
	if *addr != "" {
		if err := status.serve(*addr); err != nil {
			return finish(err)
		}
		go status.share.Watch(ctx, cmd.Output) // until the program ends
	}
	var report convert.Report
	var err error
	if step == "run" {
		// After the progress has its socket.
		if err = convert.BlockNetwork(); err == nil {
			err = conv.Run(ctx, cmd)
		}
	} else if report.Result, err = conv.Publish(ctx, cmd); err == nil {
		if err := convert.PruneRecords(cmd.Staging, recordsFor, time.Now()); err != nil {
			conv.Log.Warn("cannot remove old records", "error", err)
		}
	}
	if err != nil {
		report.Error, report.Permanent = err.Error(), convert.Permanent(err)
	}
	if *reportFile != "" {
		if err := report.Write(*reportFile); err != nil {
			conv.Log.Warn("cannot write the report", "error", err)
		}
	}
	return finish(err)
}
