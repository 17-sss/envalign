import {existsSync, readFileSync} from 'node:fs';
import {isDeepStrictEqual} from 'node:util';

export const VERSION_PATH = 'VERSION';
export const PACKAGE_JSON_PATH = 'package.json';
export const RELEASE_LABELS = ['release:major', 'release:minor', 'release:patch', 'release:none'];

const SEMVER_PATTERN = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/u;

export function parseVersion(version) {
  if (typeof version !== 'string' || !SEMVER_PATTERN.test(version)) {
    throw new Error(`Invalid release version: ${version}`);
  }
  const parts = version.split('.').map(Number);
  if (!parts.every(Number.isSafeInteger)) {
    throw new Error('Release version exceeds safe integer range');
  }
  return parts;
}

export function formatTag(version) {
  parseVersion(version);
  return `v${version}`;
}

export function parseTagVersion(tag) {
  if (typeof tag !== 'string' || !tag.startsWith('v')) {
    return null;
  }
  const version = tag.slice(1);
  if (!SEMVER_PATTERN.test(version)) {
    return null;
  }
  try {
    parseVersion(version);
    return version;
  } catch {
    return null;
  }
}

export function bumpVersion(version, bump) {
  const [major, minor, patch] = parseVersion(version);
  const next = bump === 'major' ? [major + 1, 0, 0]
    : bump === 'minor' ? [major, minor + 1, 0]
    : bump === 'patch' ? [major, minor, patch + 1] : null;
  if (!next) {
    throw new Error(`Invalid release bump: ${bump}`);
  }
  const result = next.join('.');
  parseVersion(result);
  return result;
}

export function compareVersions(left, right) {
  const a = parseVersion(left);
  const b = parseVersion(right);
  for (let index = 0; index < a.length; index += 1) {
    if (a[index] !== b[index]) {
      return a[index] > b[index] ? 1 : -1;
    }
  }
  return 0;
}

export function releaseDecision(labels) {
  const names = labels.map((label) => typeof label === 'string' ? label : label.name);
  const decisions = names.filter((name) => name?.startsWith('release:'));
  if (names.some((name) => ['major', 'minor', 'patch'].includes(name)) ||
      decisions.length !== 1 || !RELEASE_LABELS.includes(decisions[0])) {
    throw new Error(`Choose exactly one of ${RELEASE_LABELS.join(', ')}`);
  }
  return decisions[0].slice('release:'.length);
}

export function parseVersionFile(raw) {
  if (typeof raw !== 'string') {
    throw new Error('VERSION content must be a string');
  }
  const normalized = raw.endsWith('\n') ? raw.slice(0, -1) : raw;
  if (normalized.includes('\n') || normalized.includes('\r')) {
    throw new Error('VERSION must contain a single SemVer line');
  }
  parseVersion(normalized);
  return normalized;
}

export function parsePackageJson(raw) {
  if (typeof raw !== 'string') {
    throw new Error('package.json content must be a string');
  }
  let parsed;
  try {
    parsed = JSON.parse(raw);
  } catch (error) {
    throw new Error('package.json is not valid JSON', {cause: error});
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    throw new Error('package.json root must be a JSON object');
  }
  parseVersion(parsed.version);
  return parsed;
}

export function updatePackageJsonVersion(raw, nextVersion) {
  parseVersion(nextVersion);
  const parsed = parsePackageJson(raw);
  parsed.version = nextVersion;
  return `${JSON.stringify(parsed, null, 2)}\n`;
}

function defaultReadOptional(path) {
  if (path === VERSION_PATH) {
    return readFileSync(path, 'utf8');
  }
  return existsSync(path) ? readFileSync(path, 'utf8') : null;
}

export function loadReleaseState(read = defaultReadOptional) {
  const version = parseVersionFile(read(VERSION_PATH));
  const rawPackage = read(PACKAGE_JSON_PATH);
  const packageVersion = rawPackage == null ? null : parsePackageJson(rawPackage).version;
  return {version, packageVersion};
}

export function assertPullRequestVersions({base, current, decision}) {
  if (current.packageVersion !== null && current.packageVersion !== current.version) {
    throw new Error(
      `package.json version (${current.packageVersion}) must match VERSION (${current.version})`,
    );
  }
  if (!base) {
    if (decision !== 'none') {
      throw new Error('Initial VERSION registration requires release:none');
    }
    return;
  }
  if (base.version !== current.version) {
    throw new Error('Do not edit VERSION in a PR; merge automation owns version changes');
  }
  if (base.packageVersion !== null && current.packageVersion !== base.packageVersion) {
    throw new Error('Do not edit package.json version in a PR; merge automation owns version changes');
  }
}

export function assertMergedPullRequest(pr, mergeSha) {
  if (!pr.merged_at || pr.base?.ref !== 'main' || pr.merge_commit_sha !== mergeSha || !pr.base.sha) {
    throw new Error('Release requires the exact merged main PR commit');
  }
}

export function releaseSubject(number) {
  if (!/^[1-9]\d*$/u.test(String(number))) {
    throw new Error('Invalid PR number');
  }
  return `chore(release): PR #${number} 버전 갱신`;
}

export function assertVersionCommit({before, after, changedPaths, readBefore, readAfter}) {
  const paths = changedPaths.filter(Boolean).sort();
  const hasPackageJson = before.packageVersion !== null || after.packageVersion !== null;
  const expectedPaths = (hasPackageJson ? [VERSION_PATH, PACKAGE_JSON_PATH] : [VERSION_PATH]).sort();
  if (paths.length !== expectedPaths.length || paths.some((path, index) => path !== expectedPaths[index])) {
    throw new Error(`Version commit must change only ${expectedPaths.join(' and ')}`);
  }
  if (!['major', 'minor', 'patch'].some((bump) => bumpVersion(before.version, bump) === after.version)) {
    throw new Error('Version commit must perform exactly one SemVer bump');
  }
  if (parseVersionFile(readBefore(VERSION_PATH)) !== before.version) {
    throw new Error(`Unexpected pre-bump ${VERSION_PATH} content`);
  }
  if (readAfter(VERSION_PATH) !== `${after.version}\n`) {
    throw new Error(`Version commit must write ${after.version} followed by a single newline`);
  }
  if (hasPackageJson) {
    if (before.packageVersion !== before.version || after.packageVersion !== after.version) {
      throw new Error('package.json version must stay synchronized with VERSION');
    }
    const pkgBeforeRaw = readBefore(PACKAGE_JSON_PATH);
    const pkgAfterRaw = readAfter(PACKAGE_JSON_PATH);
    if (!pkgAfterRaw.endsWith('\n')) {
      throw new Error('Version commit must end package.json with a trailing newline');
    }
    const pkgBefore = parsePackageJson(pkgBeforeRaw);
    const pkgAfter = parsePackageJson(pkgAfterRaw);
    if (!isDeepStrictEqual({...pkgBefore, version: after.version}, pkgAfter)) {
      throw new Error('Version commit must change only top-level version in package.json');
    }
  }
}

export async function publishRelease({client, version, sha, number, releases}) {
  const tag = formatTag(version);
  const existingTag = await client.getTag(tag);
  const existingRelease = await client.getReleaseByTag(tag);
  if (existingTag && existingTag !== sha) {
    throw new Error(`Tag collision: ${tag} points at another commit`);
  }
  if (existingRelease && (!existingTag || existingRelease.draft || existingRelease.prerelease)) {
    throw new Error(`Existing ${tag} release is not a completed stable release`);
  }
  if (!existingTag) {
    await client.createTag(tag, sha);
  }
  if (!existingRelease) {
    const newerExists = releases.some((release) => {
      if (release.draft || release.prerelease) {
        return false;
      }
      const existingVersion = parseTagVersion(release.tag_name);
      return existingVersion !== null && compareVersions(existingVersion, version) > 0;
    });
    await client.createRelease({
      tag_name: tag,
      target_commitish: sha,
      name: tag,
      body: `PR #${number}의 Envalign 릴리스입니다. 버전: ${tag}.`,
      draft: false,
      prerelease: false,
      make_latest: newerExists ? 'false' : 'true',
    });
  }
  return tag;
}
