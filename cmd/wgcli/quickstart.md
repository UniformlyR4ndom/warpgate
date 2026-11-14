# wgcli quickstart

The short version. `wgcli guide` is the full reference; `wgcli <command> -h` lists a command's flags.

## Connect

The operator gives you a connect token (`wg1…`) and, separately, a passphrase. Keep them in a file
and source it before each command (shell state rarely persists between commands):

```
umask 077                                     # the file holds the key; keep it private
printf "export WGCLI_CONNECT=%s WGCLI_AUTH_KEY=%s WGCLI_ROOT=%s\n" 'wg1…' "'passphrase'" "$PWD" > wg.env
. ./wg.env && wgcli status                    # registers if needed, checks the key, shows defaults
```

`WGCLI_ROOT` confines every local file wgcli reads or writes to that directory. Without a token, set
`WGCLI_URL` instead (plus `WGCLI_INSECURE=1` for a self-signed certificate). Run `wgcli status`
first, and again whenever something fails unexpectedly — it localizes the problem.

## Move files

```
wgcli list -r data                            # look around; each entry's "path" feeds download
wgcli download -r -o ./collected data         # fetch a tree into ./collected, verified
wgcli upload -r -p -dir results/2026 ./out    # send a tree into a (new) remote dir, verified
```

Downloads and uploads verify SHA-256 end to end and never leave a partial file. Defaults are safe
(`id` transform, HTTP, 4 MiB chunks); set `WGCLI_TRANSFORM`, `WGCLI_BACKEND` and `WGCLI_FRAME_SIZE`
once to disguise and reshape every transfer against an inspecting proxy. `-ul` reads or writes the
upload directory instead of the download root.

## Talk to the operator

```
wgcli clip ask -reply-out reply.txt "please paste the token"   # post a note, wait, save the reply
```

`clip ask` posts a note and blocks until the operator replies, in one step; run it in the background
if your environment allows. For a file handoff instead of a note:

```
wgcli wait-file -ul -since <ts>               # wait for any new upload (ts from "clip new"), then
wgcli download -ul -o ./in <path>             # download it
```

`wait-file` with no name waits for any new file, so you needn't know it in advance. Both waits take
`-timeout` and, on timeout, print the `-since` that resumes them without a gap.

## When something fails

`wgcli status` says what to fix. A blank or odd response is usually the server's IP firewall;
commands register themselves, or run `wgcli register`. Add `-json` to any command for
machine-readable output.
