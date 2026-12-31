#!/bin/bash
# test/mac.sh EXTIRPATE.APP
# Looks at the finished app on a real Mac with real apps. It changes the
# account it runs in, so use it on a Mac made for testing.
set -u
HERE=$(cd "$(dirname "$0")" && pwd -P); OUT=$HERE/../results; mkdir -p "$OUT"; OUT=$(cd "$OUT" && pwd -P)
: > "$OUT/summary.md"; START=$SECONDS
line() { echo "[$((SECONDS - START))s] $1 $2"; echo "- $1 $2 ($((SECONDS - START))s)" >> "$OUT/summary.md"; }
limit() { local s=$1; shift; perl -e 'alarm shift; exec @ARGV or exit 127' "$s" "$@"; } # limit SECONDS COMMAND...
line i "macOS $(sw_vers -productVersion), $(uname -m), $(sysctl -n hw.ncpu) cores"
{ csrutil status; mdutil -s /; df -h; } > "$OUT/system.txt" 2>&1
limit 20 diskutil apfs list > "$OUT/apfs.txt" 2>&1
sqlite3 "/Library/Application Support/com.apple.TCC/TCC.db" 'select service, client, auth_value from access' > "$OUT/tcc.txt" 2>&1
sqlite3 "$HOME/Library/Application Support/com.apple.TCC/TCC.db" 'select service, client, auth_value from access' > "$OUT/tcc-user.txt" 2>&1
HOMEBREW_NO_AUTO_UPDATE=1 limit 240 brew install --cask claude > "$OUT/brew.txt" 2>&1; line i "Claude is $([ -d /Applications/Claude.app ] && echo there || echo missing)"
HOMEBREW_NO_AUTO_UPDATE=1 limit 120 brew install cliclick >> "$OUT/brew.txt" 2>&1
ls -la /Applications "$HOME/Library/Application Support" "$HOME/Library/Containers" "/Library/Application Support" > "$OUT/places.txt" 2>&1
if [ -d /Applications/Claude.app ]; then
  open -g -a Claude; sleep 20; screencapture -x "$OUT/0-claude.png"
  find "$HOME/Library/Application Support/Claude" 2>/dev/null | head -200 > "$OUT/claude-files.txt"
  pkill -x Claude; sleep 2
fi
ditto "$1" /Applications/Extirpate.app; X=/Applications/Extirpate.app/Contents/MacOS/extirpate
(time limit 300 "$X" sizes) > "$OUT/sizes.txt" 2>&1; line i "Scanned every app"
for a in Claude Xcode "Google Chrome" Safari; do echo "== $a"; limit 90 "$X" scan "$a" < /dev/null; done > "$OUT/scans.txt" 2>&1; line i "Scanned four one by one"
open /Applications/Extirpate.app; for n in 1 2 3 4 5; do sleep 10; screencapture -x "$OUT/$n-window.png"; done; line i "Took pictures"
{ limit 10 cliclick p:.; limit 15 osascript -e 'tell application "System Events" to tell process "Extirpate" to get {position, size} of window 1'; } > "$OUT/clicks.txt" 2>&1
cp "$HOME/Library/Application Support/Extirpate/sizes.json" "$OUT/" 2>/dev/null
cp "$HOME/Library/Logs/DiagnosticReports"/*xtirpate* "$OUT/" 2>/dev/null
line i "Finished"
