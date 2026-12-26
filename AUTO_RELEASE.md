# Automatic Release System

This repository is configured with automatic version incrementing and releases on every push to the `master` branch.

## Application and Go module versions

After Build succeeds on master, `.github/workflows/auto-release.yml` reads the DeepORG application version from `package.json`. The GitHub release, CLI, Docker images and npm packages use this version. The root tag for DeepORG 4.0.0 is `v4.0.0`.

The Go libraries and the application are released together. Version 4 uses `/v4` module paths. A future major release must update those paths before publishing.

To preview both numbers without publishing anything, run the following command at the repository root.

```bash
./scripts/release-versions.sh "$(node -p "require('./package.json').version")" patch
```

If a new major version is already in the package and lockfile and has no tag in the checked-out history, the workflow releases it exactly once. Subsequent releases use the normal increment rules.

## Version Increment Rules

The version increment is determined by your commit message:

- **Major version** (e.g., 3.0.0 → 4.0.0): Include `[major]` in your commit message
- **Minor version** (e.g., 3.0.0 → 3.1.0): Include `[minor]`, `feat:`, or `feature:` in your commit message
- **Patch version** (e.g., 3.0.0 → 3.0.1): Default for all other commits

## Examples

```bash
# These will trigger a patch release (3.0.26 → 3.0.27)
git commit -m "fix: resolve database connection issue"
git commit -m "chore: update dependencies"

# These will trigger a minor release (3.0.26 → 3.1.0)
git commit -m "feat: add new GraphQL subscription feature"
git commit -m "feature: implement caching layer [minor]"

# This will trigger a major release (3.0.26 → 4.0.0)
git commit -m "breaking: remove deprecated API endpoints [major]"
```

## Skipping Releases

To push changes without triggering a release, include `[skip-release]` in your commit message:

```bash
git commit -m "docs: update README [skip-release]"
```

## What Gets Released

The release workflow runs GoReleaser and publishes the npm packages after the tags are pushed.

- Builds binaries for all platforms (Linux, Windows, macOS)
- Creates signed releases with GPG
- Publishes to Homebrew
- Publishes to npm registry
- Creates Debian/RPM packages

## Retrying a Failed npm Publish

npm is the last step of a release. If it alone fails, the GitHub release, the Homebrew formulas and the Docker images are already out. Do not re-run the failed run: that deletes and rebuilds the whole release. Publish only the npm package instead:

```bash
gh workflow run auto-release.yml -f npm_publish_version=3.21.22
```

The package is published under two names, `deeporg` and `graphjin` (its name before the rename), and the run handles each on its own. It prints what npm is asked to trust (repository, workflow file, environment) and npm's own reason if it refuses. It does nothing for a name that already has that version, and it refuses a version older than the one npm calls `latest`.

A new package name has to exist on npm before any of this works, because a trusted publisher can only be set on a package that exists. A placeholder version is enough (`deeporg` started as `0.0.0-stage`); the first release after that publishes the real one.
