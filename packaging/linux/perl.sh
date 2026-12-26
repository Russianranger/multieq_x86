#!/usr/bin/env bash
# The Perl the Linux server was built against, for its quest scripts: Perl's
# own modules, and DBI with its MySQL driver, which some plugins use. The
# interpreter is a library (libperl) and comes with the server programs.
#
# Run it on the system the server was built on, with libdbi-perl and
# libdbd-mysql-perl installed.
# Usage: perl.sh <output folder>
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
out=$(mkdir -p "${1:?output folder}" && cd "$1" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
config() { perl -MConfig -e 'print $Config{$ARGV[0]}' "$1"; }
version=$(config version)
p="$work/pack/perl"
# The folders the launcher puts into PERL5LIB, as in the Windows pack.
mkdir -p "$p/lib" "$p/vendor/lib" "$p/site/lib"
touch "$p/site/lib/.keep"

for d in privlibexp archlibexp; do
	cp -rL "$(config $d)/." "$p/lib/"
done
rm -rf "$p/lib/CORE" # headers
find "$p/lib" -name '*.pod' -delete

while read -r root; do
	dpkg -L libdbi-perl libdbd-mysql-perl | grep "^$root/" | while read -r f; do
		[ -f "$f" ] || continue
		install -Dm644 "$f" "$p/vendor/lib/${f#"$root/"}"
	done
done < <(printf '%s\n' "$(config vendorarchexp)" "$(config vendorlibexp)" | sort -u)
test -f "$p/vendor/lib/DBD/mysql.pm"
"$here/bundle.sh" "$work/pack" perl/lib/bundled
"$here/licenses.sh" "$p/licenses" perl libdbi-perl libdbd-mysql-perl

# Every module the quests ask for has to load from here, from another place,
# and from nowhere else.
mv "$work/pack" "$work/elsewhere"
env -i PATH=/usr/bin:/bin HERE="$work/elsewhere/perl" \
	PERL5LIB="$work/elsewhere/perl/site/lib:$work/elsewhere/perl/vendor/lib:$work/elsewhere/perl/lib" \
	perl -e 'BEGIN { @INC = grep { index($_, $ENV{HERE}) == 0 } @INC }
		use strict; use warnings; use List::Util qw(shuffle min); use Scalar::Util qw(looks_like_number); use POSIX qw(ceil);
		use Time::HiRes qw(time); use JSON::PP; use Data::Dumper; use DBI;
		DBI->install_driver("mysql");
		for (values %INC) { die "$_ is not from the pack\n" if index($_, $ENV{HERE}) != 0 }
		print "Perl $^V: ", scalar(keys %INC), " modules load from the pack\n"'
mv "$work/elsewhere" "$work/pack"

zip="$out/perl-$version.zip"
rm -f "$zip"
(cd "$work/pack" && zip -qr -X "$zip" .)
ls -l "$zip"
