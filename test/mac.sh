#!/bin/bash
# test/mac.sh EXTIRPATE.APP
# Tries the finished app on a real Mac with real apps, and compares it with
# what macOS says. It installs and removes apps and changes settings, so use
# it only on a Mac made for testing.
set -u
HERE=$(cd "$(dirname "$0")" && pwd -P); OUT=$HERE/../results; mkdir -p "$OUT"; OUT=$(cd "$OUT" && pwd -P)
SUM=$OUT/summary.md; : > "$SUM"; START=$SECONDS; BAD=0
L=$HOME/Library; X=/Applications/Extirpate.app/Contents/MacOS/extirpate
note() { echo "[$((SECONDS - START))s] $*"; echo "- $* ($((SECONDS - START))s)" >> "$SUM"; }
check() { local what=$1; shift; if "$@"; then note "ok: $what"; else note "FAILED: $what"; BAD=1; fi; }
limit() { local s=$1; shift; perl -e 'alarm shift; exec @ARGV or exit 127' "$s" "$@"; } # limit SECONDS COMMAND...
picture() { screencapture -x "$OUT/$1.png"; }
kb() { du -sk "$@" 2>/dev/null | awk '{n += $1} END {print n * 1024}'; }
near() { awk -v a="$1" -v b="$2" -v slack="${3:-0.01}" 'BEGIN {d = a - b; if (d < 0) d = -d; m = b * slack; if (m < 2e6) m = 2e6; exit !(a > 0 && d <= m)}'; } # near A B [PART]
number() { awk '{u = $2 == "GB" ? 1e9 : $2 == "MB" ? 1e6 : 1e3; printf "%.0f", $1 * u}'; } # number: "1.2 GB" as bytes

note "macOS $(sw_vers -productVersion), $(uname -m), $(sysctl -n machdep.cpu.brand_string)"
HOMEBREW_NO_AUTO_UPDATE=1 limit 240 brew install --cask claude > "$OUT/brew.txt" 2>&1
HOMEBREW_NO_AUTO_UPDATE=1 limit 120 brew install cliclick >> "$OUT/brew.txt" 2>&1
check "Claude is installed" test -d /Applications/Claude.app
limit 30 open -g -a Claude; sleep 12; pkill -9 -x Claude; sleep 2; note "Claude ran" # so that it makes its real files
# What its virtual machine and its second app of the same name take up.
DATA="$L/Application Support/Claude"
mkdir -p "$DATA/vm_bundles/claudevm.bundle" "$DATA/claude-code/2.1.0"
dd if=/dev/urandom of="$DATA/vm_bundles/claudevm.bundle/rootfs.img" bs=1m count=2000 2>/dev/null
mkdir -p "$DATA/claude-code/2.1.0/claude.app/Contents/MacOS"
cp /bin/ls "$DATA/claude-code/2.1.0/claude.app/Contents/MacOS/claude"
limit 15 defaults write "$DATA/claude-code/2.1.0/claude.app/Contents/Info" CFBundleIdentifier com.anthropic.claude-code
limit 15 defaults write "$DATA/claude-code/2.1.0/claude.app/Contents/Info" CFBundleName Claude
limit 15 defaults write "$DATA/claude-code/2.1.0/claude.app/Contents/Info" CFBundleExecutable claude
limit 20 mdimport "$DATA/claude-code/2.1.0/claude.app" 2>/dev/null
limit 40 find "$L" -iname '*claude*' -not -path "$DATA/*" 2>/dev/null > "$OUT/claude-files.txt"
# Software that is no app in Applications: one with only its data, and one
# whose app lies in a folder of its own.
plain() { mkdir -p "$1"; dd if=/dev/urandom of="$1/$2" bs=1m count="$3" 2>/dev/null; } # plain FOLDER NAME MEGABYTES
plain "$L/Application Support/Winepress/games/Shooter/drive_c" game.pak 1400; plain "$L/Application Support/Winepress/engine" wine 300
plain "$L/Caches/local.winepress" x 20; plain "$L/WebKit/local.winepress" x 5; limit 15 defaults write local.winepress opened -int 3
app() { mkdir -p "$1/Contents/MacOS"; cp /bin/ls "$1/Contents/MacOS/run"; for k in "Identifier $2" "Name $3" "Executable run" "PackageType APPL"; do limit 15 defaults write "$1/Contents/Info" CFBundle$k; done; } # app PATH IDENTIFIER NAME
app "$HOME/Games/Tools/Cellar Door.app" net.cellardoor.launcher "Cellar Door"; plain "$L/Application Support/Cellar Door" vintage 200; plain "$L/Caches/net.cellardoor.launcher" x 9
plain "$L/Application Support/Oakbarrel" x 60; plain "$L/Caches/net.oakbarrel.app" x 8
ditto "$1" /Applications/Extirpate.app; note "Its data is in place"

# ---- sizes ----
limit 200 "$X" disk > "$OUT/disk.txt" 2>&1; cat "$OUT/disk.txt"
check "macOS itself is listed" grep -q "macOS $(sw_vers -productVersion)$" "$OUT/disk.txt"
used=$(diskutil info -plist /System/Volumes/Data | plutil -extract APFSContainerSize raw - ); free=$(diskutil info -plist /System/Volumes/Data | plutil -extract APFSContainerFree raw -)
listed=$(grep -v " used of " "$OUT/disk.txt" | awk '{u = $2 == "GB" ? 1e9 : $2 == "MB" ? 1e6 : 1e3; n += $1 * u} END {printf "%.0f", n}')
check "everything listed makes the whole disk ($listed of $used)" near "$listed" "$used"
(time limit 420 "$X" sizes) > "$OUT/sizes.txt" 2>&1; note "Scanned every app"
row() { tr '\r' '\n' < "$OUT/sizes.txt" | sed -E 's/^[0-9]+ of [0-9]+ *//' | grep -E "B  $1  +app" | head -1; }
for a in "Google Chrome" Firefox "Microsoft Edge"; do
  p="/Applications/$a.app"; [ -d "$p" ] || continue
  says=$(row "$a" | sed -E 's/.*app ([0-9.]+ .B), files.*/\1/' | number); real=$(kb "$p")
  check "$a itself is $says, macOS says $real" near "$says" "$real" 0.03
done
says=$(row Claude | awk '{print $1, $2}' | number); real=$(kb /Applications/Claude.app "$DATA" "$L/Caches/com.anthropic.claudefordesktop" "$L/Caches/com.anthropic.claudefordesktop.ShipIt" "$L/Logs/Claude" "$L/Caches/Homebrew/downloads"/*Claude*)
check "Claude with everything is $says, macOS says $real" near "$says" "$real" 0.03
limit 90 "$X" scan Claude > "$OUT/scan-claude.txt" 2>"$OUT/scan-errors.txt"; cat "$OUT/scan-claude.txt"
says=$(grep '^\[x\]' "$OUT/scan-claude.txt" | awk '{print $2, $3}' | while read -r n u; do echo "$n $u" | number; echo; done | awk '{n += $1} END {printf "%.0f", n}')
check "its own page has the same, $says" near "$says" "$(row Claude | awk '{print $1, $2}' | number)" 0.03
sed -n '/^Without an app/,$p' "$OUT/sizes.txt" > "$OUT/loose.txt"; cat "$OUT/loose.txt"
check "Winepress counts as one thing" grep -qE '^ *1\.8 GB  Winepress$' "$OUT/loose.txt"
check "an app in a folder of its own is found, with its data" bash -c 'tr "\r" "\n" < "$0" | grep -qE "(21|22)[0-9]([.][0-9])? MB  Cellar Door +app"' "$OUT/sizes.txt"
check "nothing of macOS counts as software without an app" bash -c '! grep -iE "apple|xtirpate" "$0"' "$OUT/loose.txt"
"$X" leftovers > "$OUT/leftovers.txt" 2>&1; cat "$OUT/leftovers.txt"
check "nothing of macOS or Extirpate counts as left over" bash -c '! grep -E "com\.apple|org\.cups|xtirpate" "$0"' "$OUT/leftovers.txt"
check "the terminal commands work" bash -c '"$0" leftovers >/dev/null && "$0" removed >/dev/null && "$0" list | grep -q "^Claude "' "$X"

# ---- removing for real ----
yes | limit 200 "$X" remove Claude > "$OUT/remove.txt" 2>&1; tail -40 "$OUT/remove.txt"
check "the app is gone" test ! -e /Applications/Claude.app
check "its data is gone" test ! -e "$DATA"
check "the app is in the Trash" test -d "$HOME/.Trash/Claude.app"
limit 60 find "$L" /Library /opt/homebrew/Caskroom /usr/local/Caskroom -iname '*claude*' -not -path '*/.Trash/*' -not -path '*/Extirpate/*' 2>/dev/null > "$OUT/claude-left.txt"; cat "$OUT/claude-left.txt"
check "nothing named after it is left" test ! -s "$OUT/claude-left.txt"

# ---- the window ----
limit 15 osascript -e 'tell application "Finder" to close windows' >/dev/null 2>&1
limit 30 open /Applications/Extirpate.app; sleep 8; picture 1-first
SIZES="$L/Application Support/Extirpate/sizes.json"
for i in $(seq 1 110); do grep -q '"finished":"20' "$SIZES" 2>/dev/null && break; sleep 5; done
check "the first scan ends" grep -q '"finished":"20' "$SIZES"
sleep 60; picture 2-everything
at=$(limit 15 osascript -e 'tell application "System Events" to tell process "Extirpate" to get position of window 1' 2>"$OUT/window.txt"); echo "$at" >> "$OUT/window.txt"
x=$(echo "$at" | cut -d, -f1 | tr -d ' '); y=$(echo "$at" | cut -d, -f2 | tr -d ' ')
mouse() { limit 10 cliclick "$1:$((${x:-0} + $2)),$((${y:-30} + $3))" >> "$OUT/window.txt" 2>&1; sleep "${4:-2}"; } # mouse KIND X Y [SECONDS]
click() { mouse c "$@"; }
press() { limit 10 cliclick "$@" >> "$OUT/window.txt" 2>&1; }
# With only Winepress left on the map, a right-click on it uninstalls all of it.
killall CoreServicesUIAgent 2>/dev/null; sleep 1 # the question whether Claude may be opened
click 905 65 1; press t:winepress; sleep 2; mouse rc 700 480 2; picture 3-menu
click 770 528 12; picture 4-ask; press kp:return; sleep 25; picture 5-gone
check "right-click uninstalls all of Winepress" test ! -e "$L/Application Support/Winepress" -a ! -e "$L/Caches/local.winepress" -a ! -e "$L/WebKit/local.winepress" -a ! -e "$L/Preferences/local.winepress.plist"
check "it is in the Trash" test -d "$HOME/.Trash/Winepress/games/Shooter"
click 110 69 3; click 420 480 3; picture 6-inside
click 110 141 3; picture 7-without; click 110 249 2; picture 8-macos; click 110 298 3; picture 9-folders
limit 15 osascript -e 'tell application "System Events" to tell appearance preferences to set dark mode to true' >/dev/null 2>&1; sleep 2; click 110 69 3; picture 10-dark
click 110 334 2; picture 11-settings
limit 15 osascript -e 'tell application "System Events" to tell appearance preferences to set dark mode to false' >/dev/null 2>&1; sleep 1
check "it is still running" pgrep -x extirpate
pkill -x extirpate; sleep 1

for a in "Cellar Door" Oakbarrel; do yes | limit 200 "$X" remove "$a" >> "$OUT/remove-others.txt" 2>&1; done; cat "$OUT/remove-others.txt"
limit 60 find "$HOME/Games" "$L" \( -iname '*cellar*door*' -o -iname '*oakbarrel*' \) -not -path '*/Extirpate/*' 2>/dev/null > "$OUT/others-left.txt"; cat "$OUT/others-left.txt"
check "nothing of the other two is left" test ! -s "$OUT/others-left.txt"

# ---- removing itself ----
yes | limit 60 "$X" uninstall-extirpate > "$OUT/self.txt" 2>&1; sleep 3
find /Applications "$L" /Library -iname '*xtirpate*' 2>/dev/null > "$OUT/self-left.txt"; cat "$OUT/self.txt" "$OUT/self-left.txt"
check "Extirpate removes itself" test ! -s "$OUT/self-left.txt"
cp "$L/Logs/DiagnosticReports"/*xtirpate* "$OUT/" 2>/dev/null && check "no crashes" false
exit $BAD
