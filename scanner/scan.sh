#!/bin/sh
# Asks Refity for an image, looks at it with Trivy, and sends back what was found. One image at a time.
#
# An image is downloaded once. What stays is the list of its packages (an SBOM), and the daily check only
# compares that with the newest vulnerabilities.
set -u

: "${SCANNER_TOKEN:?Create a token in Refity under Vulnerabilities and pass it as SCANNER_TOKEN}"
IDLE_SECONDS=${IDLE_SECONDS:-60}
SBOMS=/data/sboms
OUT=/data/out
export TRIVY_USERNAME=scanner TRIVY_PASSWORD="$SCANNER_TOKEN" TRIVY_NO_PROGRESS=true TRIVY_QUIET=true
export TRIVY_SKIP_VERSION_CHECK=true TRIVY_DISABLE_TELEMETRY=true
# Refity is usually reached inside the Docker network, without TLS.
case "$REFITY_URL" in http://*) export TRIVY_NON_SSL=true TRIVY_INSECURE=true ;; esac
REFITY_URL=${REFITY_URL%/}
REGISTRY=${REFITY_URL#*://}

trap 'exit 0' TERM INT
rm -rf "$OUT" "$TMPDIR"
mkdir -p "$SBOMS" "$OUT" "$TMPDIR"

post() { # path, file
	wget -q -O - -T 120 --header "Authorization: Bearer $SCANNER_TOKEN" --header 'Content-Type: application/octet-stream' \
		--post-file "$2" "$REFITY_URL/api/scanner/$1" 2>>"$OUT/wget.log"
}

run() { # the shell only reacts to a stop between commands, so wait for them in the background
	nice -n 10 "$@" 2>"$OUT/error" &
	child=$!
	trap 'kill $child 2>/dev/null; exit 0' TERM INT
	wait $child
	status=$?
	trap 'exit 0' TERM INT
	return $status
}

scan() { # repository, digest to pull
	sbom="$SBOMS/${2#sha256:}.json"
	if [ ! -s "$sbom" ]; then
		run trivy image --image-src remote --parallel 1 --timeout 45m --scanners vuln --format cyclonedx \
			--output "$OUT/sbom" "$REGISTRY/$1@$2" || return 1
		mv "$OUT/sbom" "$sbom"
	fi
	touch "$sbom"
	run trivy sbom --timeout 10m --scanners vuln --format json --output "$OUT/report" "$sbom"
}

echo "Scanner started, working for $REFITY_URL"
: >"$OUT/empty"
connected=
while :; do
	: >"$OUT/wget.log"
	if ! job=$(post next "$OUT/empty"); then
		[ "$connected" = no ] || echo "Refity did not accept the request, trying on: $(tail -n 1 "$OUT/wget.log")"
		connected=no
		job=
	else
		[ "$connected" = yes ] || echo "Connected"
		connected=yes
	fi
	if [ -z "$job" ]; then
		find "$SBOMS" -type f -mtime +30 -delete # of images that are gone
		sleep "$IDLE_SECONDS" &
		wait $!
		continue
	fi
	set -- $job
	started=$(date +%s)
	if scan "$1" "$2"; then
		if post "result?repository=$1&digest=$3" "$OUT/report"; then
			echo "$1@$3 done in $(($(date +%s) - started)) s"
		else
			echo "$1@$3: the result was not accepted: $(tail -n 1 "$OUT/wget.log")"
			sleep "$IDLE_SECONDS"
		fi
	else
		echo "$1@$3 failed: $(tail -n 1 "$OUT/error")"
		tail -n 5 "$OUT/error" >"$OUT/message"
		post "failed?repository=$1&digest=$3" "$OUT/message" || sleep "$IDLE_SECONDS"
	fi
	rm -rf "$OUT/report" "$OUT/sbom" "${TMPDIR:?}"/*
done
