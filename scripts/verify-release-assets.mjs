import {resolve} from 'node:path';
import {fileURLToPath, pathToFileURL} from 'node:url';
import {GitHubApiClient} from './github-api.mjs';
import {expectedReleaseAssetNames} from './npm-runtime.mjs';
import {formatTag, parseTagVersion, parseVersion} from './release-versioning.mjs';

const repositoryRoot = fileURLToPath(new URL('..', import.meta.url));

function option(args, name) {
  const index = args.indexOf(name);
  const value = args[index + 1];
  if (index === -1 || !value || value.startsWith('--')) {
    throw new Error(`Missing ${name}`);
  }
  return value;
}

export function assertReleaseAssetsComplete(release, version) {
  const tag = formatTag(version);
  if (!release) {
    throw new Error(`GitHub Release ${tag} does not exist yet`);
  }
  if (release.draft || release.prerelease) {
    throw new Error(`GitHub Release ${tag} must be a published stable release`);
  }
  const actualNames = new Set((release.assets ?? []).map((asset) => asset.name));
  const missing = expectedReleaseAssetNames(version).filter((name) => !actualNames.has(name));
  if (missing.length > 0) {
    throw new Error(`GitHub Release ${tag} is missing required assets: ${missing.join(', ')}`);
  }
  return expectedReleaseAssetNames(version);
}

export async function main(args = process.argv.slice(2)) {
  const rawTag = option(args, '--tag');
  const version = parseTagVersion(rawTag);
  if (!version) {
    throw new Error(`Invalid release tag: ${rawTag} (expected vX.Y.Z)`);
  }
  parseVersion(version);

  const client = new GitHubApiClient({repositoryRoot});
  client.verifyRepository();
  const release = await client.getReleaseByTag(rawTag);
  const verified = assertReleaseAssetsComplete(release, version);
  console.log(`Verified ${verified.length} GitHub Release assets for ${rawTag}.`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  main().catch((error) => {
    console.error(error.message);
    process.exitCode = 1;
  });
}
