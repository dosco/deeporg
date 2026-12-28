# Limit the Go build cache on macOS

This optional tool checks the default Go build cache at `~/Library/Caches/go-build`.
It covers all Go projects for the current user. It leaves downloaded modules,
fuzz inputs and custom `GOCACHE` directories alone.

Above 20 GiB it removes the oldest entries first, aiming for 15 GiB. This is
a soft limit. It keeps entries used in the last two hours and skips cleanup
when Go is running or the process check fails.

Run these commands from this directory. Preview the cleanup first.

```sh
./go-cache-trim
```

Run `./go-cache-trim --apply` for a one-time cleanup.

## Optional hourly cleanup

The LaunchAgent runs at login and once an hour. Loading it also runs the
first check immediately. It uses the installed copy of the script.

```sh
mkdir -p "$HOME/.local/bin" "$HOME/Library/LaunchAgents"
script="$HOME/.local/bin/go-cache-trim"
agent="$HOME/Library/LaunchAgents/local.go-cache-trim.plist"
install -m 700 go-cache-trim "$script"
plutil -insert ProgramArguments.2 -string "$script" -o "$agent" local.go-cache-trim.plist.in
launchctl bootstrap "gui/$(id -u)" "$agent"
```

To stop and remove the scheduled cleanup, run the following commands.

```sh
agent="$HOME/Library/LaunchAgents/local.go-cache-trim.plist"
launchctl bootout "gui/$(id -u)" "$agent"
rm "$agent" "$HOME/.local/bin/go-cache-trim"
```
