#!/bin/bash
# Wick's one look: every cheap number of the machine in one call (`bash look.sh`), as `key: value`
# lines. It only reads. The slow parts run side by side, and the Go and npm caches are measured
# with robocopy /L (a listing, it copies nothing) on Windows, which takes seconds where du takes
# minutes there; elsewhere with du -sk.
# Sizes are in bytes (disk: size, free). A thing it could not measure says "n/a: <why>".
export MSYS_NO_PATHCONV=1 MSYS2_ARG_CONV_EXCL='*'
tmp="$(mktemp -d 2>/dev/null || echo "${TMPDIR:-/tmp}/wick-look.$$")"; mkdir -p "$tmp"
trap 'rm -r "$tmp" 2>/dev/null' EXIT
win=0; case "$(uname -s)" in MINGW*|MSYS*|CYGWIN*) win=1;; esac

bytes() { # bytes <folder>: its total size in bytes
  local d="$1"
  [ -n "$d" ] && [ -d "$d" ] || { echo "n/a: no such folder"; return; }
  if [ "$win" = 1 ]; then
    robocopy "$d" 'C:\wick-nowhere' /L /E /NJH /NDL /NFL /NP /BYTES /R:0 /W:0 /MT:16 /XJ 2>/dev/null |
      awk '$1=="Bytes" {print $3; f=1} END {if(!f) print "n/a: robocopy gave no total"}'
  else
    du -sk "$d" 2>/dev/null | awk '{print $1*1024}'
  fi
}
cache() { # cache <name> <path command...>: where it is, then its size
  local name="$1"; shift
  local p; p="$("$@" 2>/dev/null | tail -1 | tr -d '\r')"
  if [ -z "$p" ]; then echo "$name: n/a: tool not found" > "$tmp/$name"; return; fi
  echo "$name: $(bytes "$p") ($p)" > "$tmp/$name"
}

cache go-build go env GOCACHE &
cache go-mod go env GOMODCACHE &
cache npm-cache npm config get cache &
if [ "$win" = 1 ]; then
  powershell -NoProfile -Command "\$l=(Get-CimInstance Win32_Processor | Measure-Object -Property LoadPercentage -Average).Average; \"load-percent: \$l\"; Get-CimInstance Win32_LogicalDisk -Filter 'DriveType=3' | ForEach-Object { 'disk {0}: size={1} free={2}' -f \$_.DeviceID, \$_.Size, \$_.FreeSpace }" 2>/dev/null | tr -d '\r' > "$tmp/win" &
else
  { echo "load: $(cat /proc/loadavg 2>/dev/null || uptime) (cpus: $(nproc 2>/dev/null || echo ?))"; df -Pk 2>/dev/null | awk 'NR>1 {printf "disk %s: size=%d free=%d used=%s\n", $6, $2*1024, $4*1024, $5}'; } > "$tmp/win" &
fi
wait

echo "time: $(date +%Y-%m-%dT%H:%M:%S%z)"
cat "$tmp/win"
for n in go-build go-mod npm-cache; do cat "$tmp/$n" 2>/dev/null || echo "$n: n/a: not measured"; done
