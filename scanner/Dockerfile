# Looks for known vulnerabilities in the images of a Refity registry. Optional, see scan.sh.
FROM aquasec/trivy:0.77.0

COPY scan.sh /scan.sh
RUN chmod 755 /scan.sh

ENV REFITY_URL=http://backend:5000 \
    TRIVY_CACHE_DIR=/data/trivy \
    TMPDIR=/data/tmp

VOLUME /data
ENTRYPOINT ["/scan.sh"]
