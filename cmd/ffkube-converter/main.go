// ffkube-converter converts one media file according to a TranscodeProfile.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
	"github.com/Toastyice/ffkube/internal/profile"
)

func usage(fs *flag.FlagSet) {
	fmt.Fprint(fs.Output(), `Usage:
  ffkube-converter --profile FILE --dry-run SOURCE
  ffkube-converter --profile FILE --dry-run --input DIR --output DIR SOURCE
  ffkube-converter --profile FILE --input DIR --output DIR --staging DIR --trash DIR SOURCE

  ffkube-converter run --scratch DIR [--input NAME=FILE]... [--output DIR --staging DIR] -- FFMPEG-ARGUMENTS
  ffkube-converter publish --scratch DIR --output DIR --staging DIR

  ffkube-converter publish-folder --input DIR --output DIR --staging DIR --trash DIR -- SOURCE...

SOURCE is a file inside --input. Its path below --input is kept in --output.
The four folders must be on the same filesystem and must not overlap.

"run" starts ffmpeg in an empty folder below --scratch, without access to the network, and "publish" moves
all files that it left there to --output. "publish-folder" publishes the results of several runs with --hold
together. There, each SOURCE is a path below --input. All three have their own --help.

After an interruption, run the same command again to finish the job.

Exit codes: 0 done, 1 failed but may be retried, 2 crashed,
10 this file cannot be converted, 64 wrong usage.

Flags:
`)
	fs.PrintDefaults()
}

// recordsFor is how long a success is remembered in the staging folder. It should be
// longer than Kubernetes repeats a Job, by default 48 hours.
const recordsFor = 7 * 24 * time.Hour

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "run" || os.Args[1] == "publish") {
		os.Exit(runCommand(os.Args[1], os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "publish-folder" {
		os.Exit(publishFolder(os.Args[2:]))
	}
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("ffkube-converter", flag.ContinueOnError)
	fs.Usage = func() { usage(fs) }
	var (
		profilePath = fs.String("profile", "", "TranscodeProfile YAML `file`, or env:NAME")
		dryRun      = fs.Bool("dry-run", false, "show what would happen and change nothing; with --input, as JSON")
		input       = fs.String("input", "", "input `folder`")
		output      = fs.String("output", "", "output `folder`")
		staging     = fs.String("staging", "", "`folder` for finished files that are not published yet")
		trash       = fs.String("trash", "", "`folder` for originals, grouped by day")
		scratch     = fs.String("scratch", "", "local `folder` for encoding (default: the system's temp folder)")
		scratchMax  = fs.Int64("scratch-limit", 0, "stop if the result needs more than this many `bytes` in --scratch; 0 means no limit")
		threads     = fs.Int("threads", 0, "encoder threads; 0 uses all available cores, up to the container's CPU limit")
		keep        = fs.Bool("keep-original", false, "leave the source where it is")
		hold        = fs.Bool("hold", false, "leave the result in --staging and the source in its place, until \"publish-folder\"")
		id          = fs.String("id", "", "`name` of this request, if several convert the same source; a retry needs the same one")
		retention   = fs.Duration("trash-retention", 0, "after a success, remove trash older than this; 0 keeps it")
		progress    = fs.String("progress-addr", "", "serve progress as JSON on this `address`")
		reportFile  = fs.String("report-file", "", "write the result or error to this `file`")
		expectBytes = fs.Int64("expect-bytes", 0, "fail if the source has another size")
		expectMtime = fs.Int64("expect-mtime", 0, "fail if the source has another modification time (Unix `seconds`)")
		ffmpeg      = fs.String("ffmpeg", "ffmpeg", "ffmpeg `program`")
		ffprobe     = fs.String("ffprobe", "ffprobe", "ffprobe `program`")
	)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return convert.ExitUsage
	}
	bad := func(err any) int {
		fmt.Fprintln(os.Stderr, "error:", err)
		return convert.ExitUsage
	}
	if *profilePath == "" || fs.NArg() != 1 {
		return bad("--profile and exactly one SOURCE are required, see --help")
	}
	if *hold && (*keep || *id != "") {
		return bad("--hold does not work with --keep-original or --id")
	}
	if *threads < 0 {
		return bad("--threads must not be negative")
	}
	if *scratchMax < 0 {
		return bad("--scratch-limit must not be negative")
	}
	prof, err := loadProfile(*profilePath)
	if err != nil {
		return bad(err)
	}

	if *threads == 0 {
		*threads = runtime.GOMAXPROCS(0) // knows about container limits
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	status := &progressStatus{log: log}
	conv := &convert.Converter{FFmpeg: *ffmpeg, FFprobe: *ffprobe, Threads: *threads, Log: log, Progress: status.set, ScratchLimit: *scratchMax}
	if *progress != "" {
		if err := status.serve(*progress); err != nil {
			return finish(err)
		}
		if *input != "" {
			go status.share.Watch(ctx, *input) // until the program ends
		}
	}

	source := fs.Arg(0)
	if *dryRun && *input == "" {
		return finish(showPlan(ctx, conv, source, prof))
	}

	folders := convert.Folders{Input: *input, Output: *output, Staging: *staging, Trash: *trash}
	for name, dir := range map[string]string{"input": *input, "output": *output, "staging": *staging, "trash": *trash} {
		optional := *dryRun && name != "output" || *keep && name == "trash"
		if dir == "" && !optional {
			return bad("--" + name + " is required")
		}
	}
	rel, err := relativeTo(*input, source)
	if err != nil {
		return bad(err)
	}
	req := convert.Request{
		Profile: prof, Folders: folders, Source: rel, Scratch: *scratch, KeepOriginal: *keep, Hold: *hold, ID: *id,
		ExpectBytes: *expectBytes, ExpectMtime: *expectMtime,
	}
	var res *convert.Result
	var preview *convert.Preview
	var shown any
	if *dryRun {
		preview, err = conv.Preview(ctx, req)
		shown = preview
	} else {
		res, err = conv.Convert(ctx, req)
		shown = res
	}
	if *reportFile != "" {
		report := convert.Report{Result: res, Preview: preview}
		if err != nil {
			report.Error, report.Permanent = err.Error(), convert.Permanent(err)
		}
		if err := report.Write(*reportFile); err != nil {
			log.Warn("cannot write the report", "error", err)
		}
	}
	if err != nil {
		return finish(err)
	}
	if !*dryRun {
		prune(log, folders, *retention)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return finish(enc.Encode(shown))
}

// prune removes what is too old. The conversion was a success, so a problem here is only
// a warning.
func prune(log *slog.Logger, folders convert.Folders, retention time.Duration) {
	if retention > 0 {
		removed, err := convert.PruneTrash(folders.Trash, retention, time.Now())
		if err != nil {
			log.Warn("cannot empty the trash", "error", err)
		} else if len(removed) > 0 {
			log.Info("emptied old trash", "days", removed)
		}
	}
	if err := convert.PruneRecords(folders.Staging, recordsFor, time.Now()); err != nil {
		log.Warn("cannot remove old records", "error", err)
	}
}

func finish(err error) int {
	switch {
	case err == nil:
		return 0
	case convert.Permanent(err):
		fmt.Fprintln(os.Stderr, "error:", err)
		return convert.ExitPermanent
	default:
		fmt.Fprintln(os.Stderr, "error:", err)
		return convert.ExitRetry
	}
}

func relativeTo(root, file string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absFile, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absRoot, absFile)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return "", fmt.Errorf("%s is not inside %s", file, root)
	}
	return rel, nil
}

func loadProfile(from string) (*v1alpha1.TranscodeProfile, error) {
	if name, ok := strings.CutPrefix(from, "env:"); ok {
		return profile.Parse([]byte(os.Getenv(name)))
	}
	return profile.Load(from)
}
