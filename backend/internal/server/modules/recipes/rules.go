package recipes

import (
	"regexp"
	"strings"
)

// Rules for recipe text (B274). web/src/features/recipes/rules.ts has the same
// rules for display; both run web/src/features/recipes/testdata/rules.json.

const (
	// takeOutVerbs take an ingredient out of the pot instead of adding it.
	takeOutVerbs = `(?:捞出|捞起|捞掉|挑出|挑掉|拣出|夹出|丢弃|丢掉|扔掉|倒掉|去掉|盛出|盛起)`
	// listItem is one more ingredient in "花椒、八角". It cannot hold a verb
	// that adds or cooks, so "捞出后加盐和葱花" is not a list.
	listItem = `[^、和与及后再的加下放倒撒淋入拌炒煮炸煎烧炖蒸焖腌]{1,6}`
	listSep  = `[、和与及]`
	nameTail = `[粒片段块丝末瓣籽叶节]?(?:等(?:香料|调料|大料)?)?`
	// takenOutEnd is what may follow the ingredients of a take out: nothing,
	// a remark, or the next action on what is left ("后…").
	takenOutEnd = `(?:出来|出|来|掉|不要|丢掉|扔掉|丢弃|不用|备用|待用|沥干|沥水|控干|水分|放凉|放一旁|放一边|装盘|即可)*(?:(?:后|之后|以后|再|并).*)?$`
)

var (
	clauseBreak = regexp.MustCompile(`[，,。．；;！!？?：:\n（）()]`)
	// "捞出锅里的花椒、八角": the verb stands before the name.
	verbBefore = regexp.MustCompile(takeOutVerbs + `(?:了|掉)?(?:[^的]{1,6}的)?(?:` + listItem + listSep + `)*$`)
	afterList  = regexp.MustCompile(`^` + nameTail + `(?:` + listSep + listItem + `)*(?:都|全部)?` + takenOutEnd)
	// "把花椒、八角捞出": the name stands before the verb.
	listStart = regexp.MustCompile(`(?:^(?:然后|最后|接着|随后|之后|再|先)?(?:把|将)?|把|将)(?:[^的把将]{1,6}的)?(?:` + listItem + listSep + `)*$`)
	verbAfter = regexp.MustCompile(`^` + nameTail + `(?:` + listSep + listItem + `)*(?:都|全部|全|一起|也|用漏勺|用筷子)*` +
		takeOutVerbs + takenOutEnd)

	tipsHeading = regexp.MustCompile(`(?i)^\s*(?:#{1,6}[ \t]*)?(?:\*\*|__)?[ \t]*(?:备注和要点|备注与要点|备注|要点|小贴士|notes and tips|notes|tips)` +
		`[ \t]*[:：]?[ \t]*(?:\*\*|__)?[ \t]*[:：]?[ \t]*#*[ \t]*(?:\r?\n|$)`)

	dishHint      = regexp.MustCompile(`(?:以上|上述|所有|全部|各种)的?(?:调料|调味料|佐料|配料|食材|材料|用量|分量|份量)[^。；;！!（）()\n]*`)
	dishHintWords = regexp.MustCompile(`增减|调整|口味|喜好|酌情|自行|自选|随意|参考`)
	emptyParens   = regexp.MustCompile(`（\s*）|\(\s*\)`)
	hintLeadIn    = regexp.MustCompile(`(?:注意|备注|注)[:：]?$`)
)

// onlyTakenOut reports whether the text names the ingredient only to take it
// out. An ingredient the same text also adds or cooks is not "only".
func onlyTakenOut(text, name string) bool {
	if name == "" {
		return false
	}
	found := false
	for _, clause := range clauseBreak.Split(text, -1) {
		for from := 0; ; {
			i := strings.Index(clause[from:], name)
			if i < 0 {
				break
			}
			i += from
			from = i + len(name)
			before, after := clause[:i], clause[from:]
			taken := verbBefore.MatchString(before) && afterList.MatchString(after) ||
				listStart.MatchString(before) && verbAfter.MatchString(after)
			if !taken {
				return false
			}
			found = true
		}
	}
	return found
}

// stripTipsHeading drops a first line that only repeats the section title.
func stripTipsHeading(tips string) string {
	loc := tipsHeading.FindStringIndex(tips)
	if loc == nil {
		return tips
	}
	return strings.TrimSpace(tips[loc[1]:])
}

// splitDishHint takes a remark about the whole dish, like "以上调料按口味增减",
// out of one field of an ingredient. hint is empty when there is none.
func splitDishHint(s string) (rest, hint string) {
	for _, loc := range dishHint.FindAllStringIndex(s, -1) {
		found := s[loc[0]:loc[1]]
		if !dishHintWords.MatchString(found) {
			continue
		}
		rest = emptyParens.ReplaceAllString(s[:loc[0]]+s[loc[1]:], "")
		rest = strings.Trim(rest, " \t，,、。；;")
		rest = strings.Trim(hintLeadIn.ReplaceAllString(rest, ""), " \t，,、。；;")
		return rest, strings.TrimSpace(found)
	}
	return s, ""
}
