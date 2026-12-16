#!/usr/bin/env bash
# Creates a new package version by copying the latest and updating version fields
# Usage: ./scripts/add-version.sh <package-name> <new-version>
# Example: ./scripts/add-version.sh cardano-up 0.20.0

set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "Usage: $0 <package-name> <new-version>"
  echo "Example: $0 cardano-up 0.20.0"
  exit 1
fi

PACKAGE_NAME="$1"
NEW_VERSION="$2"
PACKAGE_DIR="packages/${PACKAGE_NAME}"

if [[ ! -d "$PACKAGE_DIR" ]]; then
  echo "ERROR: Package directory not found: $PACKAGE_DIR"
  exit 1
fi

# Find the latest version file by sorting versions. This assumes every
# existing file is a stable X.Y.Z version: plain `sort -V` ranks a prerelease
# suffix (e.g. 1.0.0-rc1) after the stable release it precedes, so it isn't
# safe to use if a prerelease file is ever added alongside stable ones.
LATEST_FILE=$(find "$PACKAGE_DIR" -maxdepth 1 -name "${PACKAGE_NAME}-*.yaml" -type f | sort -V | tail -1)

if [[ -z "$LATEST_FILE" ]]; then
  echo "ERROR: No existing version files found for package: $PACKAGE_NAME"
  exit 1
fi

# Extract old version from the latest file
OLD_VERSION=$(grep -E '^version:' "$LATEST_FILE" | head -1 | awk '{print $2}')
NEW_FILE="${PACKAGE_DIR}/${PACKAGE_NAME}-${NEW_VERSION}.yaml"

if [[ -f "$NEW_FILE" ]]; then
  echo "ERROR: Version file already exists: $NEW_FILE"
  exit 1
fi

echo "Creating new version for $PACKAGE_NAME"
echo "  Source: $LATEST_FILE (version $OLD_VERSION)"
echo "  Target: $NEW_FILE (version $NEW_VERSION)"

# Copy the file
cp "$LATEST_FILE" "$NEW_FILE"

# Update the version field
sed -i "s/^version: .*/version: ${NEW_VERSION}/" "$NEW_FILE"

echo ""
echo "Created: $NEW_FILE"
echo ""
echo "Please review the changes:"
diff -u "$LATEST_FILE" "$NEW_FILE" || true
