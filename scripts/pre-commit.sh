#!/usr/bin/env bash
# Prevent accidentally committing compiled binary executables
set -e

for file in $(git diff --cached --name-only --diff-filter=ACM); do
    if [ -f "$file" ]; then
        mime=$(file -b --mime-type "$file" 2>/dev/null || true)
        case "$mime" in
            application/x-executable*|application/x-mach-binary*|application/x-dosexec*|application/x-sharedlib*)
                echo "❌ [PRE-COMMIT ERROR] Attempting to commit binary file: $file ($mime)"
                echo "   Executables must NOT be committed to git. Please unstage or delete it."
                exit 1
                ;;
        esac
    fi
done
