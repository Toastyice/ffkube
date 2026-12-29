package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Toastyice/ffkube/internal/convert"
)

// publishFolder publishes what earlier runs with --hold have left in the staging folder.
func publishFolder(args []string) int {
	fs := flag.NewFlagSet("ffkube-converter publish-folder", flag.ContinueOnError)
	var f convert.Folders
	fs.StringVar(&f.Input, "input", "", "input `folder`")
	fs.StringVar(&f.Output, "output", "", "output `folder`")
	fs.StringVar(&f.Staging, "staging", "", "`folder` with the finished files")
	fs.StringVar(&f.Trash, "trash", "", "`folder` for originals, grouped by day")
	reportFile := fs.String("report-file", "", "write the result or error to this `file`")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return convert.ExitUsage
	}
	if f.Input == "" || f.Output == "" || f.Staging == "" || f.Trash == "" || fs.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "error: --input, --output, --staging, --trash and at least one SOURCE are required")
		return convert.ExitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	conv := &convert.Converter{Log: slog.New(slog.NewTextHandler(os.Stderr, nil)), LockWait: 30 * time.Second}
	res, err := conv.PublishFolder(ctx, f, fs.Args())
	report := convert.Report{Folder: res}
	if err != nil {
		report.Error, report.Permanent = err.Error(), convert.Permanent(err)
	}
	if *reportFile != "" {
		// Without the report, nobody would hear of the files that failed.
		err = errors.Join(err, report.Write(*reportFile))
	} else if res != nil && len(res.Failed) > 0 {
		err = fmt.Errorf("%d files were not published", len(res.Failed))
	}
	return finish(err)
}
