package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/Toastyice/ffkube/api/v1alpha1"
	"github.com/Toastyice/ffkube/internal/convert"
	"github.com/Toastyice/ffkube/internal/plan"
)

func showPlan(ctx context.Context, conv *convert.Converter, source string, prof *v1alpha1.TranscodeProfile) error {
	info, p, err := conv.Plan(ctx, source, prof)
	if err != nil {
		return err
	}
	fmt.Printf("Source:  %s\nProfile: %s\n", source, prof.Name)
	if p.Move {
		fmt.Printf("Action:  move unchanged (%s)\n", p.Reason)
		return nil
	}
	fmt.Print("Action:  convert\n\nTracks:\n")
	for _, o := range p.Outputs {
		what := "copy"
		if !o.Copied() {
			what = "encode to " + o.Codec
		}
		fmt.Printf("  %-34s %s (%s)\n", plan.Describe(o.Source), what, o.Reason)
	}
	for _, d := range p.Dropped {
		fmt.Printf("  removed: %s\n", d)
	}
	for _, w := range p.Warning {
		fmt.Printf("  warning: %s\n", w)
	}
	cmd := convert.ShellQuote(append([]string{conv.FFmpeg}, p.Args(info.Path, "OUTPUT"+p.Extension())...))
	fmt.Printf("\nCommand:\n  %s\n", strings.TrimSpace(cmd))
	return nil
}
