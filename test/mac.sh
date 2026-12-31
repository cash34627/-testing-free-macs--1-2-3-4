#!/bin/bash
# test/mac.sh EXTIRPATE.APP: first look at a real Mac.
set -u
HERE=$(cd "$(dirname "$0")" && pwd -P); OUT=$HERE/../results; mkdir -p "$OUT"; OUT=$(cd "$OUT" && pwd -P)
: > "$OUT/summary.md"
line() { echo "$1  $2"; echo "- $1 $2" >> "$OUT/summary.md"; }
line i "$(sw_vers -productVersion) $(uname -m) $(sysctl -n hw.ncpu) cores"
(cd "$HERE/.." && go test ./... 2>&1 | tail -80) > "$OUT/units.txt"
csrutil status > "$OUT/sip.txt" 2>&1
sqlite3 "/Library/Application Support/com.apple.TCC/TCC.db" 'select service, client, auth_value from access' > "$OUT/tcc.txt" 2>&1
sqlite3 "$HOME/Library/Application Support/com.apple.TCC/TCC.db" 'select service, client, auth_value from access' > "$OUT/tcc-user.txt" 2>&1
brew install --cask claude > "$OUT/brew.txt" 2>&1
ditto "$1" /Applications/Extirpate.app; X=/Applications/Extirpate.app/Contents/MacOS/extirpate
ls -la "$HOME/Library/Application Support" "$HOME/Library/Containers" /Applications /Library/"Application Support" > "$OUT/places.txt" 2>&1
open -a Claude; sleep 25; screencapture -x "$OUT/0-claude.png"
ls -laR "$HOME/Library/Application Support/Claude" 2>/dev/null | head -100 > "$OUT/claude-files.txt"
osascript -e 'tell application "Claude" to quit' > /dev/null 2>&1 &
sleep 3
(time "$X" sizes) > "$OUT/sizes.txt" 2>&1
"$X" scan Claude > "$OUT/scan-claude.txt" 2>&1
df -h > "$OUT/df.txt"; diskutil apfs list > "$OUT/apfs.txt" 2>&1; mdutil -s / > "$OUT/spotlight.txt" 2>&1
open /Applications/Extirpate.app; for n in 1 2 3 4; do sleep 12; screencapture -x "$OUT/$n-window.png"; done
system_profiler SPDisplaysDataType > "$OUT/display.txt" 2>&1
which cliclick >> "$OUT/display.txt"; brew install cliclick >> "$OUT/brew.txt" 2>&1; cliclick p:. >> "$OUT/display.txt" 2>&1
osascript -e 'tell application "System Events" to tell process "Extirpate" to get {position, size} of window 1' >> "$OUT/display.txt" 2>&1
log show --last 3m --predicate 'process == "extirpate"' --style compact 2>/dev/null | tail -100 > "$OUT/log.txt"
cp "$HOME/Library/Application Support/Extirpate/sizes.json" "$OUT/" 2>/dev/null
cp "$HOME/Library/Logs/DiagnosticReports"/*.ips "$OUT/" 2>/dev/null
true
