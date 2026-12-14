#!/bin/sh
# Creates the civil-os-dev bucket in SeaweedFS and uploads the instance
# metadata the gateway reads. Local development only, with the throwaway
# "setup" identity from dev/seaweedfs/s3.json. Run by the compose
# "seaweedfs-init" service; safe to run again on every `up`.
set -eu

BUCKET=civil-os-dev
S3="aws --endpoint-url http://s3.localhost:8333 s3"
S3API="aws --endpoint-url http://s3.localhost:8333 s3api"

if ! $S3API head-bucket --bucket "$BUCKET" >/dev/null 2>&1; then
  $S3 mb "s3://$BUCKET"
fi

$S3 cp /seed/instance-metadata.json "s3://$BUCKET/instance-metadata.json" \
  --content-type application/json
