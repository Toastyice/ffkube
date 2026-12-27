package plan

import (
	"slices"
	"strings"

	"github.com/Toastyice/ffkube/internal/media"
)

// setDefault marks one of the tracks for players to start with: the best one in the
// first language that has any. All others lose the mark, because players choose
// differently among several. Without a match, nothing changes.
func setDefault(tracks []Output, languages []string, suits func(media.Stream) int) {
	best := -1
	for _, l := range languages {
		most := 0
		for i, o := range tracks {
			if o.Source.Language() != media.NormalizeLanguage(l) {
				continue
			}
			// Among equals, somebody may have chosen before. Else the first one wins, so
			// never an added stereo version, which follows its surround track.
			n := 2 * suits(o.Source)
			if n > 0 && isDefault(o.Source) {
				n++
			}
			if n > most {
				best, most = i, n
			}
		}
		if best >= 0 {
			break
		}
	}
	if best < 0 {
		return
	}
	for i := range tracks {
		o := &tracks[i]
		o.Default = new(i == best)
		if i == best && !isDefault(o.Source) {
			o.Reason += ", now the default"
		}
	}
}

func isDefault(s media.Stream) bool { return s.Disposition["default"] == 1 }

// suitsAudio returns 0 for a track that nobody wants to start with.
func suitsAudio(s media.Stream) int {
	if special(s) {
		return 0
	}
	return 1
}

// suitsSubtitles prefers full subtitles. Those with only the signs, songs or foreign
// parts would leave out nearly everything that is said.
func suitsSubtitles(s media.Stream) int {
	title := strings.ToLower(s.Tags["title"])
	has := func(words ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(title, w) })
	}
	switch {
	case special(s), s.Disposition["forced"] == 1, has("forced", "erzwungen"),
		has("sign", "song", "schilder") && !has("full", "dialog"):
		return 0
	case s.Disposition["hearing_impaired"] == 1, has("sdh", "hearing", "hörgesch"):
		return 1
	}
	return 2
}
