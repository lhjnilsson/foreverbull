#!/usr/bin/env bash
# Place the optional OpenFIGI key for fbenv, or leave the path absent.
# OPENFIGI_API_KEY is read from the environment. When OPENFIGI_KEY_FILE is
# set and the key is non-empty, a new file is created in that directory
# under umask 077 and renamed into place. An empty key removes a stale
# file. A symlink is refused. The key is never printed.
set -euo pipefail

key="${OPENFIGI_API_KEY:-}"
dest="${OPENFIGI_KEY_FILE:-}"
tmp=""

cleanup() {
  if [[ -n "${tmp}" && -e "${tmp}" ]]; then
    rm -f -- "${tmp}"
  fi
}
trap cleanup EXIT

if [[ -n "${dest}" && -L "${dest}" ]]; then
  echo "OpenFIGI key file is a symlink" >&2
  exit 1
fi

# A value that is only whitespace would make fbenv reject an empty file.
if [[ -z "${key}" || -z "${key//[[:space:]]/}" ]]; then
  echo "OpenFIGI key: not set"
  if [[ -z "${dest}" ]]; then
    exit 0
  fi
  if [[ -e "${dest}" ]]; then
    rm -f -- "${dest}"
  fi
  exit 0
fi

echo "OpenFIGI key: set"
if [[ -z "${dest}" ]]; then
  exit 0
fi

dir="$(dirname -- "${dest}")"
mkdir -p -- "${dir}"
# The new file is created under this umask, then renamed over any regular
# file. rename does not reuse that file's inode.
umask 077
tmp="$(mktemp --tmpdir="${dir}" .openfigi-api-key.XXXXXX)"
printf '%s\n' "${key}" >"${tmp}"
chmod 600 -- "${tmp}"

if [[ -L "${dest}" ]]; then
  echo "OpenFIGI key file is a symlink" >&2
  exit 1
fi
mv -f -- "${tmp}" "${dest}"
tmp=""

if [[ -L "${dest}" ]]; then
  echo "OpenFIGI key file is a symlink" >&2
  exit 1
fi
mode="$(stat -c '%a' -- "${dest}")"
if [[ "${mode}" != "600" || ! -s "${dest}" ]]; then
  rm -f -- "${dest}"
  if [[ "${mode}" != "600" ]]; then
    echo "OpenFIGI key file is readable by group or others" >&2
  else
    echo "OpenFIGI key file is empty" >&2
  fi
  exit 1
fi
