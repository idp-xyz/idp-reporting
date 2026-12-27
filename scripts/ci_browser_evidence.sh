#!/usr/bin/env bash
# Runs the real-browser evidence of the console in one go (CI job "browser", docs/CONSOLE.md "真实浏览器检查"):
#   1. scripts/browser_console_s06c.mjs  – the shell, the pages, the drawers and panels at 1440 → 390, light and dark, contrast
#   2. scripts/browser_library_s06b.mjs  – the template centre, its samples, PDF previews and wizard
#   3. scripts/ux_baseline_s07.mjs       – the core-task baseline (T8 出具 since S09-G, T9 筛选后冻结并导出 since S20-B, T11 格式与小计 since S23-B, T12 定时报表的结果 since S25-C, T13 按时刻筛选 since S26-C), held to the numbers of docs/UX_BASELINE_S07.md
#   4. the same script with --tasks team – the three team-space tasks of two people (S12-D), held to their own numbers there
#      and with --tasks reader – what somebody who may only read pays for a published report (S28-C, the acceptance task of M1) and for having
#      it run by itself (R2, S28-E), and with --tasks modeler – from a view of a real PostgreSQL to a report that a reader opens, four people's
#      tasks and no code (D1–D4, S31-C, the acceptance task of M2), and with --tasks files – a table that no system holds, from a paste to a result
#      (F1–F3, S31-F), with --tasks large – a report of 23456 rows (L1, S29-D, the acceptance task of M3), with --tasks summary – the
#      same rows added up in the groups a reader asks for (S1, S30-D, the acceptance task of M5), and with --tasks print – the labels
#      of three hundred lines as one PDF (P1, S32-B)
#   5. scripts/browser_english_s17a.mjs  – the English console (S17-A) at 1440 and 390: overflow, cut-off controls, Chinese left
#   6. scripts/browser_embed_s03n.mjs    – the embed pages in a product's sandboxed frame (S03-N; one report since S28-E): what the frame may do,
#      who may not frame it, and that the token and the values stay where they belong. Only a real browser enforces a frame's sandbox.
# Each run gets a fresh reporting-demo (memory store, its own directories) and a fresh headless Chrome profile: the scripts assume an
# identity with nothing saved yet. The prototype is not in the repository, so its screens and the side-by-side pairs are skipped.
#
# Usage: scripts/ci_browser_evidence.sh OUT_DIR
# It also uses the three ports after PORT: for the product pages of the embed run (python3 -m http.server) and for the stand-in for PHI (L2).
# The modeler's tasks need a database: scripts/demo_warehouse.sql on an empty one, and REPORTING_WAREHOUSE_OPTIONS, the path of the connection's
#   options (the object of docs/DEPLOYMENT.md "Connecting a database directly") for the account that file makes, with the environment variable
#   its auth_env names. Without them the script stops at the start: nothing is skipped silently.
# Environment: REPORTING_TYPST, REPORTING_TYPST_SHA256, REPORTING_PDF_FONTS (scripts/fetch_pdf_tools.py), GO (default go),
#   CHROME (default google-chrome), CDP_PORT (default 9347). With CHROME_RUNNING=1 a Chrome already listening on CDP_PORT is used
#   (a local run against Windows Chrome from WSL) and none is started or stopped. The held numbers have no override: changing
#   them means changing this file and docs/UX_BASELINE_S07.md in the same pull request.
set -euo pipefail
out=${1:?usage: scripts/ci_browser_evidence.sh OUT_DIR}
root=$(cd "$(dirname "$0")/.." && pwd)
mkdir -p "$out"; out=$(cd "$out" && pwd)
: "${REPORTING_TYPST:?}" "${REPORTING_TYPST_SHA256:?}" "${REPORTING_PDF_FONTS:?}" "${REPORTING_WAREHOUSE_OPTIONS:?}"
[ -r "$REPORTING_WAREHOUSE_OPTIONS" ] || { echo "REPORTING_WAREHOUSE_OPTIONS names no readable file" >&2; exit 2; }
GO=${GO:-go}; CHROME=${CHROME:-google-chrome}; CDP_PORT=${CDP_PORT:-9347}; PORT=${PORT:-7860}
work=$(mktemp -d); server=; chrome=; hosts=()
cleanup() { for h in ${hosts[@]+"${hosts[@]}"}; do kill "$h" 2>/dev/null || true; done; [ -n "$server" ] && kill "$server" 2>/dev/null || true; [ -n "$chrome" ] && kill "$chrome" 2>/dev/null || true; rm -rf "$work"; }
trap cleanup EXIT

(cd "$root" && "$GO" build -o "$work/reporting-demo" ./cmd/reporting-demo)
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/token"; chmod 600 "$work/token"
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/colleague"; chmod 600 "$work/colleague"
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$work/reader"; chmod 600 "$work/reader"

start() { # a fresh server (with the flags in demo_flags) and, unless one is running, a fresh browser
  local data="$work/data-$1"; mkdir -p "$data"/{layouts,dashboards,templates,backgrounds}; chmod 700 "$data"/*
  REPORTING_DEMO_TOKEN=$(cat "$work/token") REPORTING_DEMO_COLLEAGUE_TOKEN=$(cat "$work/colleague") REPORTING_DEMO_READER_TOKEN=$(cat "$work/reader") "$work/reporting-demo" -profile contract-simulator -memory -listen "127.0.0.1:$PORT" \
    -layout-directory "$data/layouts" -dashboard-directory "$data/dashboards" -template-directory "$data/templates" -background-directory "$data/backgrounds" \
    -pdf-typst "$REPORTING_TYPST" -pdf-typst-sha256 "$REPORTING_TYPST_SHA256" -pdf-fonts "$REPORTING_PDF_FONTS" \
    "${demo_flags[@]}" > "$out/server-$1.log" 2>&1 &
  server=$!
  for _ in $(seq 1 100); do curl -fsS -o /dev/null "http://127.0.0.1:$PORT/console/" && break; sleep 0.2; done
  curl -fsS -o /dev/null "http://127.0.0.1:$PORT/console/"
  if [ "${CHROME_RUNNING:-0}" != 1 ]; then
    "$CHROME" --headless=new --remote-debugging-port="$CDP_PORT" --user-data-dir="$work/chrome-$1" --no-first-run --no-default-browser-check \
      --no-proxy-server --disable-gpu --window-size=1440,900 about:blank > "$out/chrome-$1.log" 2>&1 &
    chrome=$!
    for _ in $(seq 1 100); do curl -fsS -o /dev/null "http://127.0.0.1:$CDP_PORT/json/version" && break; sleep 0.2; done
  fi
  curl -fsS -o /dev/null "http://127.0.0.1:$CDP_PORT/json/version"
}
stop() {
  kill "$server" 2>/dev/null || true; wait "$server" 2>/dev/null || true; server=
  if [ -n "$chrome" ]; then kill "$chrome" 2>/dev/null || true; wait "$chrome" 2>/dev/null || true; chrome=; fi
}

failed=0
# S31-C: the product the platform reads itself, on synthetic tables in memory, for the looks of its page.
# S32-B: and the product of many lines, for the look of three hundred labels.
# L2: and a stand-in for PHI, for the looks of the labels' page.
export REPORTING_DEMO_PHI_KEY=stand-in
node "$root/scripts/phi_stand_in.mjs" --port $((PORT + 3)) > "$out/phi.log" 2>&1 &
hosts+=($!)
labels=(-phi "http://127.0.0.1:$((PORT + 3))")
demo_flags=(-direct demonstration -lines 6300 "${labels[@]}")
run() { # name script args...
  local name=$1; shift
  start "$name"
  if (cd "$root" && node "$@" --token-file "$work/token" --base "http://127.0.0.1:$PORT" --cdp "$CDP_PORT"); then echo "== $name: pass"; else echo "== $name: FAIL"; failed=1; fi
  stop
}
run console scripts/browser_console_s06c.mjs --out "$out/console" --colleague-token-file "$work/colleague"
demo_flags=()
run library scripts/browser_library_s06b.mjs --out "$out/library"
# S25-C: T12 opens what a scheduled report left, so this demo looks for due reports every second and its sources vouch for a day.
demo_flags=(-schedule-interval 1s -scope-lifetime 24h)
run baseline scripts/ux_baseline_s07.mjs --out "$out/baseline.json" --label ci
# S28-E: so does R2, whose person has a report run by itself.
run baseline-reader scripts/ux_baseline_s07.mjs --out "$out/baseline-reader.json" --label ci --tasks reader --colleague-token-file "$work/colleague" --reader-token-file "$work/reader"
demo_flags=()
run baseline-team scripts/ux_baseline_s07.mjs --out "$out/baseline-team.json" --label ci --tasks team --colleague-token-file "$work/colleague"
# S31-C: the acceptance task of M2, on a real database read with a read-only account.
demo_flags=(-direct "$REPORTING_WAREHOUSE_OPTIONS")
run baseline-modeler scripts/ux_baseline_s07.mjs --out "$out/baseline-modeler.json" --label ci --tasks modeler --colleague-token-file "$work/colleague" --reader-token-file "$work/reader"
# S31-F: a table people give the platform, confirmed by a second person.
demo_flags=(-files)
run baseline-files scripts/ux_baseline_s07.mjs --out "$out/baseline-files.json" --label ci --tasks files --colleague-token-file "$work/colleague"
# S29-D: the acceptance task of M3, on a product whose results have more than a thousand rows.
demo_flags=(-lines 23456)
run baseline-large scripts/ux_baseline_s07.mjs --out "$out/baseline-large.json" --label ci --tasks large --colleague-token-file "$work/colleague" --reader-token-file "$work/reader"
# S30-D: the acceptance task of M5, on the same product: its lines added up, and in another way.
run baseline-summary scripts/ux_baseline_s07.mjs --out "$out/baseline-summary.json" --label ci --tasks summary --colleague-token-file "$work/colleague" --reader-token-file "$work/reader"
# S32-B: printing, the first acceptance task of M4: the labels of three hundred lines as one PDF.
demo_flags=(-lines 6300)
run baseline-print scripts/ux_baseline_s07.mjs --out "$out/baseline-print.json" --label ci --tasks print --colleague-token-file "$work/colleague" --reader-token-file "$work/reader"
# S24-C: the official documents, the second: three issued at once, one of them cancelled.
demo_flags=()
run baseline-issue scripts/ux_baseline_s07.mjs --out "$out/baseline-issue.json" --label ci --tasks issue --colleague-token-file "$work/colleague"
# ADR 0041: a document of what people type, with no data at all.
run baseline-fill scripts/ux_baseline_s07.mjs --out "$out/baseline-fill.json" --label ci --tasks fill --colleague-token-file "$work/colleague" --reader-token-file "$work/reader"
demo_flags=(-direct demonstration -files -lines 6300 "${labels[@]}")
# S17-A: the English console, last (it leaves the profile with no stored language choice, so a Chinese run after it would not see one).
run english scripts/browser_english_s17a.mjs --out "$out/english" --colleague-token-file "$work/colleague"

# S28-E: the embed. Its script names three origins and not one: the platform, the product's page that the platform lists, and a stranger's.
mkdir -p "$work/downloads"
demo_flags=(-embed-origin "brant-contract-demo=http://127.0.0.1:$((PORT + 1))" -embed-origin "shipment-contract-demo=http://127.0.0.1:$((PORT + 1))")
start embed
for p in $((PORT + 1)) $((PORT + 2)); do
  python3 -m http.server "$p" --bind 127.0.0.1 -d "$root/console/embed-host" > "$out/host-$p.log" 2>&1 &
  hosts+=($!)
  for _ in $(seq 1 100); do curl -fsS -o /dev/null "http://127.0.0.1:$p/" && break; sleep 0.2; done
done
if (cd "$root" && node scripts/browser_embed_s03n.mjs --out "$out/embed" --token-file "$work/token" --colleague-token-file "$work/colleague" \
  --platform "http://127.0.0.1:$PORT" --host "http://127.0.0.1:$((PORT + 1))" --stranger "http://127.0.0.1:$((PORT + 2))" \
  --download-dir "$work/downloads" --download-dir-wsl "$work/downloads" --cdp "$CDP_PORT"); then echo "== embed: pass"; else echo "== embed: FAIL"; failed=1; fi
stop

# The baseline is held to docs/UX_BASELINE_S07.md: a slice may lower these numbers, never raise them without saying so there.
hold() { # file clicks pages shells deadEnds
node -e '
const t=JSON.parse(require("fs").readFileSync(process.argv[1],"utf8")).totals;
const [clicks,pages,shells,deadEnds]=process.argv.slice(2).map(Number);
const max={clicks,pages,shells,deadEnds};
const over=Object.keys(max).filter(k=>t[k]>max[k]);
console.log("== baseline totals",JSON.stringify(t),"held to",JSON.stringify(max));
if(over.length){console.error("== baseline: over the documented numbers: "+over.join(", "));process.exit(1);}
' "$@"
}
# S09-G added task T8 (出具) to the core tasks: its own 5 clicks and 1 page switch are in these totals (T1–T7 measure 30 / 9 on the same run;
# docs/UX_BASELINE_S07.md "T8：出具"). The dialogs and the texts are not held. S09-D (the company picker, ADR 0015) changed no held number:
# T1 and T2 no longer type the company (texts 5 → 3), the one listed company being chosen already (docs/UX_BASELINE_S07.md "公司选择器").
# S20-B added task T9 (筛选后冻结并导出: the data drawer, a filter, a sort key, the snapshot, the workbook): its own 9 clicks and 1 page
# switch are in these totals (T1–T8 measure 35 / 10 on the same run and on main; docs/UX_BASELINE_S07.md "T9：筛选后冻结并导出").
# S23-B added task T11 (选列、设置格式和小计、保存、导出 Excel) after T9: its own 5 clicks are in these totals, and no page switch (T9 leaves
# the person on the workbench; T1–T9 measure 44 / 11 on the same run and on main; docs/UX_BASELINE_S07.md "T11：格式与小计").
# S25-C added task T12 (定时报表 → 运行记录 → 下载结果) after T11: its own 3 clicks and 1 page switch are in these totals (T1–T11 measure 49 / 11
# on the same run; docs/UX_BASELINE_S07.md "T12：定时报表的结果").
# S26-C added task T13 (找出 10:00 以后签收的运单) after T12: its own 4 clicks and 1 page switch are in these totals (T1–T12 measure 52 / 12 on
# the same run; docs/UX_BASELINE_S07.md "T13：按时刻筛选").
# S28-C made the reports the first page (ADR 0031): T1, which starts at the workbench, pays one click and one page switch to get there
# (T1–T13 measured 56 / 13 before; docs/UX_BASELINE_S07.md "R1：只读者用报表").
# ADR 0037 (2026-12-25) walked the console from the person's side: T9 a click less, T2 a page more, the list of dashboards.
hold "$out/baseline.json" 56 15 0 0 || failed=1
# S12-D: the team tasks. Their one dead end is the approver's: the studio needs their own authorized data before it opens a template.
# S28-C: T8 starts at the workbench too and pays the same (25 / 8 before).
# S28-D added task T14 (存为报表 → 保存; the colleague publishes) after T10: its own 10 clicks and 2 page switches are in these totals.
# ADR 0037: a template that is opened gets its data by itself, so the approver has no dead end any more (36 / 11 / 0 / 1 before).
hold "$out/baseline-team.json" 32 9 0 0 || failed=1
# S28-C: the acceptance task of M1. A person who holds the viewer role alone: sign in, open the report, change a condition, run, download.
# S28-E added R2 (设为定时 → 运行记录 → 打开那次结果): its own 4 clicks and 2 page switches are in these totals.
hold "$out/baseline-reader.json" 9 2 0 0 || failed=1
# S31-C: the acceptance task of M2: the dataset (7 / 1), its publication (5 / 0), the report and its publication (12 / 2), the reader (4 / 0).
hold "$out/baseline-modeler.json" 28 3 0 0 || failed=1
# S31-F: a table no system holds: given (F1), confirmed and made a dataset (F2), published and read (F3).
hold "$out/baseline-files.json" 22 2 0 0 || failed=1
# S29-D: the acceptance task of M3: a detail report of 23456 rows, a page in the middle, the last one, the whole workbook.
hold "$out/baseline-large.json" 6 0 0 0 || failed=1
# S30-D: the acceptance task of M5: the report, the run, four choices of the form of its summary, the workbook.
hold "$out/baseline-summary.json" 8 0 0 0 || failed=1
# S32-B: printing, the first acceptance task of M4: two conditions, the run, the labels, one of them taken out, the file.
hold "$out/baseline-print.json" 8 0 0 0 || failed=1
# S24-C: the official documents, the second acceptance task of M4: three issued at once (7 / 1), one of them cancelled (2 / 0).
# ADR 0037: the data comes with the document (two clicks less) and nothing is ticked beforehand (one more).
hold "$out/baseline-issue.json" 8 1 0 0 || failed=1
# ADR 0041: a template of one's own fields, made, published and filled in (16 / 4), and two documents of a table from a spreadsheet (6 / 0).
hold "$out/baseline-fill.json" 22 4 0 0 || failed=1
exit $failed
