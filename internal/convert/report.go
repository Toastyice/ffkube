package convert

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
)

// The operator and ffkube-converter must agree on these.
const (
	ExitRetry     = 1  // may work on another try
	ExitCrash     = 2  // chosen by Go for a panic, so not used for anything else
	ExitPermanent = 10 // this file will never work
	ExitUsage     = 64 // wrong flags or profile

	ProgressPort = 8080
)

// Report is what a finished run tells the operator, through the container's
// termination message.
type Report struct {
	Result  *Result  `json:"result,omitempty"`
	Preview *Preview `json:"preview,omitempty"` // instead of a result, with --dry-run
	// Folder is set instead of a result by PublishFolder.
	Folder    *FolderResult `json:"folder,omitempty"`
	Error     string        `json:"error,omitempty"`
	Permanent bool          `json:"permanent,omitempty"`
}

// Kubernetes cuts termination messages at 4096 bytes, which would leave
// broken JSON.
const maxReport = 4096

func (r Report) encode() ([]byte, error) {
	if r.Result != nil {
		c := *r.Result
		c.Dropped = nil // in the log
		r.Result = &c
	}
	if r.Preview != nil {
		c := *r.Preview
		if len(c.Reason) > 1500 {
			c.Reason = c.Reason[:1500] + "..."
		}
		r.Preview = &c
	}
	if len(r.Error) > 1500 {
		r.Error = r.Error[:1500] + "..."
	}
	if r.Folder != nil {
		r.Folder = &FolderResult{Failed: maps.Clone(r.Folder.Failed)}
	}
	for {
		data, err := json.Marshal(r)
		if err != nil || len(data) <= maxReport {
			return data, err
		}
		// Paths are left out as a whole, because half of one would mislead. The log has
		// all of them.
		if r.Result != nil && r.Result.Source != "" {
			r.Result.Source = "" // the operator knows it
		} else if r.Result != nil && len(r.Result.Warnings) > 0 {
			r.Result.Warnings = r.Result.Warnings[:len(r.Result.Warnings)-1]
		} else if r.Result != nil && r.Result.Trash != "" {
			r.Result.Trash = ""
		} else if r.Result != nil && r.Result.Output != "" {
			r.Result.Output = ""
		} else if p := r.Preview; p != nil && len(p.Dropped) > 0 {
			p.Dropped = p.Dropped[:len(p.Dropped)-1]
		} else if p != nil && len(p.Warnings) > 0 {
			p.Warnings = p.Warnings[:len(p.Warnings)-1]
		} else if p != nil && len(p.Reason) > 0 {
			p.Reason = p.Reason[:len(p.Reason)/2]
		} else if p != nil && p.Output != "" {
			p.Output = ""
		} else if f := r.Folder; f != nil && f.shorten() {
			continue
		} else if len(r.Error) > 0 {
			r.Error = r.Error[:len(r.Error)/2]
		} else {
			return nil, fmt.Errorf("report has %d bytes, more than %d", len(data), maxReport)
		}
	}
}

// Write stores the report. The file may already exist, as it does in a pod.
func (r Report) Write(path string) error {
	data, err := r.encode()
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// Progress is served over HTTP while a file is being converted.
type Progress struct {
	Stage   string `json:"stage"`
	Percent int32  `json:"percent"`
	// FPS and Speed are known only while encoding, and are averages since
	// ffmpeg started; Speed 1 is as fast as playback.
	FPS              float64 `json:"fps,omitempty"`
	Speed            float64 `json:"speed,omitempty"`
	RemainingSeconds int64   `json:"remainingSeconds,omitempty"`
	// ShareSilent means that the conversion waits for the media share.
	ShareSilent bool `json:"shareSilent,omitempty"`
}

const (
	StageChecking   = "Checking"  // reads the whole source
	StageSampling   = "Sampling"  // tries crf values, only with targetVMAF
	StageMeasuring  = "Measuring" // the loudness, only if the profile asks for it
	StageEncoding   = "Encoding"
	StageCopying    = "Copying" // instead of Encoding, if the video stays as it is
	StageVerifying  = "Verifying"
	StageComparing  = "Comparing" // every pixel with the source, only for ffv1
	StageScoring    = "Scoring"   // only if the profile asks for VMAF
	StagePublishing = "Publishing"
)
