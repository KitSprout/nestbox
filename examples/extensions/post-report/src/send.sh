#!/bin/sh
# Posts the report on standard input to the address in NESTBOX_EXT_SET_URL,
# with the token in the file NESTBOX_EXT_SECRET_TOKEN names, when there is one.
#
# It exits with 0 only once the receiver has answered that it has the report:
# after anything else nestbox tries again, and the next report covers all since
# the last one taken. 6 says the receiver could not be reached.
set -eu

url=${NESTBOX_EXT_SET_URL:?no address to post to}
set -- --silent --show-error --fail --max-time 60 --header 'Content-Type: application/json' --data-binary @- --output /dev/null --write-out '%{http_code}'
token=${NESTBOX_EXT_SECRET_TOKEN:-}
if [ -n "$token" ] && [ -s "$token" ]; then
  # In a file of its own: a command line can be read by every user.
  header=$(mktemp)
  trap 'rm -f "$header"' EXIT
  printf 'Authorization: Bearer %s\n' "$(cat "$token")" >"$header"
  set -- "$@" --header "@$header"
fi

code=0
answer=$(curl "$@" "$url") || code=$?
case $code:$answer in
0:2??) exit 0 ;;
0:*) # such as a redirect, which --fail lets pass
  printf 'error: the address answered %s\n' "$answer" >&2
  exit 1
  ;;
esac
case $code in
6 | 7 | 28) exit 6 ;; # no such host, no connection, no answer in time
*) exit 1 ;;
esac
