/*
 * 菜谱文字的显示规则（B274）。和后端的 rules.go 是同一套，
 * 两边的测试都读 testdata/rules.json。
 */

/** 把食材拿出锅的动作，提到的食材不算这一步要加的。 */
const TAKE_OUT =
  "(?:捞出|捞起|捞掉|挑出|挑掉|拣出|夹出|丢弃|丢掉|扔掉|倒掉|去掉|盛出|盛起)";
/** “花椒、八角”里的下一个食材。里面不能有加入、烹饪的动词。 */
const ITEM = "[^、和与及后再的加下放倒撒淋入拌炒煮炸煎烧炖蒸焖腌]{1,6}";
const SEP = "[、和与及]";
const NAME_TAIL = "[粒片段块丝末瓣籽叶节]?(?:等(?:香料|调料|大料)?)?";
/** 拿出来之后可以接的话：没有了、一句补充、对剩下东西的下一步（“后……”）。 */
const END =
  "(?:出来|出|来|掉|不要|丢掉|扔掉|丢弃|不用|备用|待用|沥干|沥水|控干|水分|放凉|放一旁|放一边|装盘|即可)*(?:(?:后|之后|以后|再|并).*)?$";

const CLAUSE_BREAK = /[，,。．；;！!？?：:\n（）()]/;
// “捞出锅里的花椒、八角”：动词在名字前面。
const VERB_BEFORE = new RegExp(
  `${TAKE_OUT}(?:了|掉)?(?:[^的]{1,6}的)?(?:${ITEM}${SEP})*$`,
);
const AFTER_LIST = new RegExp(
  `^${NAME_TAIL}(?:${SEP}${ITEM})*(?:都|全部)?${END}`,
);
// “把花椒、八角捞出”：名字在动词前面。
const LIST_START = new RegExp(
  `(?:^(?:然后|最后|接着|随后|之后|再|先)?(?:把|将)?|把|将)(?:[^的把将]{1,6}的)?(?:${ITEM}${SEP})*$`,
);
const VERB_AFTER = new RegExp(
  `^${NAME_TAIL}(?:${SEP}${ITEM})*(?:都|全部|全|一起|也|用漏勺|用筷子)*${TAKE_OUT}${END}`,
);

/** 正文只在拿出来时提到这个食材。同一段里也加入或烹饪过的不算。 */
export function onlyTakenOut(text: string, name: string): boolean {
  if (!name) return false;
  let found = false;
  for (const clause of text.split(CLAUSE_BREAK)) {
    for (
      let i = clause.indexOf(name);
      i >= 0;
      i = clause.indexOf(name, i + name.length)
    ) {
      const before = clause.slice(0, i);
      const after = clause.slice(i + name.length);
      const taken =
        (VERB_BEFORE.test(before) && AFTER_LIST.test(after)) ||
        (LIST_START.test(before) && VERB_AFTER.test(after));
      if (!taken) return false;
      found = true;
    }
  }
  return found;
}

const TIPS_HEADING =
  /^\s*(?:#{1,6}[ \t]*)?(?:\*\*|__)?[ \t]*(?:备注和要点|备注与要点|备注|要点|小贴士|notes and tips|notes|tips)[ \t]*[:：]?[ \t]*(?:\*\*|__)?[ \t]*[:：]?[ \t]*#*[ \t]*(?:\r?\n|$)/i;

/** 去掉只是重复栏目标题的第一行。 */
export function stripTipsHeading(tips: string): string {
  const found = TIPS_HEADING.exec(tips);
  return found ? tips.slice(found[0].length).trim() : tips;
}
