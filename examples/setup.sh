#!/bin/sh
# Makes a small repository with a mistake in it, a script that repairs it, and the settings of a worker.
# Usage: sh examples/setup.sh <new folder> [address of the desk]
set -eu
[ $# -ge 1 ] || { echo "Usage: sh examples/setup.sh <new folder> [address of the desk]" >&2; exit 2; }
[ ! -e "$1" ] || { echo "$1 exists already. Choose a new folder." >&2; exit 1; }
mkdir -p "$1/first/src"
cd "$1"
here=$(pwd)
desk=${2:-http://127.0.0.1:8080}

cat > first/src/fare.sh <<'X'
#!/bin/sh
# Prints the price of a ticket. Adults pay 4, children pay 2.
case "$1" in
  adult) echo 4 ;;
  child) echo 4 ;;
esac
X
cat > first/test.sh <<'X'
#!/bin/sh
bad=0
price() { [ "$(sh src/fare.sh "$1")" = "$2" ] || { echo "--- FAIL: $1"; bad=1; }; }
price adult 4
exit $bad
X
git init -q --bare -b main team.git
git -C first init -q -b main
git -C first add -A
git -C first -c user.name=Example -c user.email=example@example.com -c commit.gpgsign=false commit -q -m "Prices of tickets"
git -C first push -q "$here/team.git" main
rm -rf "$here/first"

# The solver. It could just as well start your own coding tool.
cat > repair.sh <<'X'
#!/bin/sh
# Slipway starts this in a fresh copy of the project. The issue is in the file $SLIPWAY_ISSUE.
set -eu
sed 's/child) echo 4/child) echo 2/' src/fare.sh > src/fare.new
cat src/fare.new > src/fare.sh
rm src/fare.new
sed 's/^price adult 4$/&\
price child 2/' test.sh > test.new
cat test.new > test.sh
rm test.new
echo '{"cause": "The line for children had the price for adults.", "change": "Children pay 2. A new test covers them.", "look": "Whether 2 is still the right price."}' > "$SLIPWAY_RESULT"
X

cat > worker.json <<X
{
  "server": "$desk",
  "token_file": "token",
  "work": "work",
  "repos": {
    "example/fares": {
      "url": "team.git",
      "push": true,
      "checks": {
        "tests": {"run": ["sh", "test.sh"], "seconds": 30}
      },
      "scripts": {
        "repair": {"run": ["sh", "$here/repair.sh"], "seconds": 30}
      }
    }
  }
}
X
: > token
chmod 600 token
echo "Ready: $here"
echo "Put the token of a worker into $here/token"
