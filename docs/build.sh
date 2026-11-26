#!/bin/sh
# Builds the manual into manual/, which the binary embeds. Needs MkDocs 1.x with the Material
# theme (with Nix: nix shell --impure --expr '(builtins.getFlake "nixpkgs").legacyPackages.${builtins.currentSystem}.python3.withPackages (p: [p.mkdocs-material])').
# Run from the repository's root; docs/shots.sh retakes the screenshots first when the page changed.
set -eu
mkdocs build --strict
# The search is English only: the theme's language packs (under other licenses) are never
# loaded, so they are not shipped; nor are the source maps.
rm -rf manual/assets/javascripts/lunr
find manual -name '*.map' -delete
