package meta

import (
	"path/filepath"
	"regexp"
	"strings"
)

// FileFamilyKey groups a main PDF with its SI/mmc/附件 siblings.
// Empty means "no reliable family" — do not merge on this alone.
func FileFamilyKey(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}

	// Elsevier ScienceDirect PII: 1-s2.0-S2542519626000616-mmc1
	if m := elsevierPIIRe.FindStringSubmatch(base); len(m) > 1 {
		return "pii:" + strings.ToUpper(m[1])
	}
	stripped := stripPublisherFileDecorations(base)
	if m := elsevierPIIRe.FindStringSubmatch(stripped); len(m) > 1 {
		return "pii:" + strings.ToUpper(m[1])
	}

	// Nature article code shared by main + supplements when named alike
	stem := StripFilenameNoise(base)
	stem = stripPublisherFileDecorations(stem)
	if natureFileRe.MatchString(stem) {
		return "nature:" + strings.ToLower(stem)
	}

	// Long cleaned filename stem (title-like names + 附件/副本 stripped)
	n := NormalizeTitle(stem)
	if len([]rune(n)) >= MinTitleNormLen {
		return "stem:" + n
	}
	return ""
}

// Filename cues that this file is supporting material rather than the main article.
var supplementName = regexp.MustCompile(`(?i)(?:` +
	`附件|附录|补充材料|附加材料|` +
	`supporting[\s_.-]*info(?:rmation)?|supporting[\s_.-]*materials?|` +
	`supplementary[\s_.-]*(?:info(?:rmation)?|materials?|data|files?|figs?|tables?)?|` +
	`online[\s_.-]*resources?|additional[\s_.-]*files?|data[\s_.-]*sheets?|` +
	`moesm\d+(?:_esm)?|` +
	`(?:^|[-_ .])(?:mmc|esm|si|suppl|supplement(?:ary)?|appendix)[-_ .0-9]*(?:$|[-_ .])` +
	`)`)

func IsSupplement(path string) bool {
	name := filepath.Base(path)
	return supplementName.MatchString(strings.TrimSuffix(name, filepath.Ext(name)))
}
