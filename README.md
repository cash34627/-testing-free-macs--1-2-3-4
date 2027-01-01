# Extirpate

An uninstaller for Apple silicon Macs (macOS 13 or later). It shows how much each app really takes up, including everything it keeps elsewhere, and moves an app with all of it to the Trash. It then searches again until nothing certain is left. It also shows what fills the whole disk.

## Install

1. Unzip `Extirpate.zip` and drag **Extirpate** into Applications.
2. Open it. It isn't notarized by Apple, so macOS refuses the first time. Go to **System Settings > Privacy & Security**, scroll down, and click **Open Anyway**.
3. Turn on **Full Disk Access** for it in the same place. Without it, macOS hides sandboxed apps' files and may block removal.

Every new build needs Full Disk Access again. macOS ties the switch to one exact build of an app without an Apple Developer certificate: after an update it still looks on but no longer counts. **Settings > Full Disk Access** checks what macOS really allows, resets the old switch, and reopens the app.

The sidebar is real Liquid Glass on macOS 26 and newer, and the older frosted material before that.

## Uninstall

Choose **Extirpate > Uninstall Extirpate…** in the menu bar, or the same button in Settings. It lists what goes, then removes the app and everything it stored. What it holds from version 3 or earlier goes to the Trash first.

## The first launch

Extirpate scans every app on the Mac once. That can take several minutes, and you can use the app or quit meanwhile; it carries on where it stopped. The sizes are saved. Later launches scan only apps that are new, were updated, or were last scanned more than an hour ago.

An app's size is the app itself plus every file that would be selected if you uninstalled it. Files that only might belong to it aren't counted, but the list says how much that is. The list, the app's own page and Storage all use the same numbers.

macOS itself and the apps that come with it are listed too, with a lock, because they take up space even though they can't be uninstalled.

## What a scan does

It stops at about a minute, and repeats while it is still learning new identifiers.

1. Reads the app itself: identifiers, components, signature, updater settings, and the Library folders its code names.
2. Asks a running app which files it is writing to.
3. Goes through every Library folder where apps keep things, for you and for all users.
4. Reads installer receipts, background items, terminal commands, and browser connections that point into the app.
5. Searches deeper for its identifiers, inside other folders too, and asks Spotlight for them everywhere else.
6. Looks inside what it found for components it didn't know about, and starts over with those.

| Evidence | Result |
| --- | --- |
| Named with the app's identifier, or that of one of its components | Selected |
| Shared storage declared in the app's signature | Selected, unless another app declares it too |
| Points into the app, or starts a program from it | Selected |
| Placed by the app's installer, and named after the app or its developer | Selected, except fonts |
| Placed by the app's installer under another name, such as a shared framework | Shown, not selected |
| The running app is writing to it | Selected |
| *Exactly* the app's name, with or without a version number | Selected, unless it's a common word or another app has it |
| Folder named in the app's code | Selected only if the name fits too |
| Folder with the app's name in Documents, Movies and so on | Shown, not selected |
| Same developer, second copy, downloaded installer, hidden folder | Shown, not selected |

Names are never matched on part of a word. If another app has an equal claim to a file, it is left unselected and says which app. If the other claim is stronger, the file isn't shown.

iCloud documents, synced folders and lines in your shell settings are listed but never touched.

## Looking for what was missed

- **Every uninstall** scans again when the files are gone, removes anything else that is certainly the app's, and repeats that up to four times. Then it checks each path on the disk. What is uncertain, or needs another password, is listed on the same page for you to decide.
- **Leftovers** lists files named for apps that aren't installed, and lets you search again for any app you removed.
- **Apps thrown away in Finder** are pointed out, because their files stay behind.
- **Searching Apps** for something that isn't installed offers to look for its files by name.

## Storage

Measures the whole startup disk: used, free, and what uses it. The map shows every folder by size, with a glimpse of what is inside; click to go in. Click a color in the bar to list the largest things of that kind, wherever they are. An item that belongs to an app says which one.

**macOS** is the system itself. **System data** is what macOS counts but shows to no app: snapshots, search indexes and other accounts. **Cleared when needed** is what macOS frees by itself, so it counts as available, as in Finder. **Easy to clear** groups what can usually go, and ticks nothing for you.

Not removable there: macOS, the standard folders themselves, Keychains, Mail, Messages, photo and music libraries, anything an app keeps in your Library (uninstall the app instead), hidden folders other software relies on, and synced folders such as iCloud Drive, where deleting would reach your other devices.

Time Machine can keep deleted files in local copies for up to a day, so free space may grow later.

## What happens on removal

- The app is asked to quit normally, so it can offer to save. It is only forced if you say so.
- If the app itself can't be moved, or you cancel the password prompt, nothing changes.
- Everything goes to the Trash. Space is freed when you empty it, or with **Delete for Good**, which deletes only what that removal put there.
- To get something back, open the Trash, right-click it and choose **Put Back**. Things that needed your password, and caches and logs, may not have that command; drag those out instead.
- Files that are in the Trash already are deleted for good when you remove them.
- Saved passwords stay unless you tick them, and don't go to the Trash.
- An app that other software depends on, such as the one providing the developer tools, comes with a warning.
- Items installed for all users need your password, which is asked for before anything moves. That step checks every path again itself.

## Limits

- Apps built into macOS can't be removed.
- System extensions are switched off by macOS, not by Extirpate. Use the developer's own uninstaller first if there is one.
- A file you saved from an app under a name of your own, such as `Documents/thesis.txt`, can't be recognised as the app's.
- Folders that macOS refuses to open are named in the results, because something may be in them.

## Command line

`/Applications/Extirpate.app/Contents/MacOS/extirpate help`

## Build

`./build.sh` needs Go 1.27 or later. `go test ./...` runs the tests on any system, against a pretend Mac in a temporary folder. `test/mac.sh` tries the finished app on a real Mac and compares its sizes with those of `du`; it removes apps, so only run it on a Mac made for testing. GitHub does that for every change, on macOS 26, 15 and 14.

The Apple logo marks macOS where it is listed, and belongs to Apple. Extirpate isn't made or endorsed by Apple.
