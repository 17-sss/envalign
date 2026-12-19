import {execFileSync} from 'node:child_process';
import {appendFileSync, existsSync, readFileSync, writeFileSync} from 'node:fs';
import {resolve} from 'node:path';
import {fileURLToPath, pathToFileURL} from 'node:url';
import {GitHubApiClient, collectPaginated} from './github-api.mjs';
import {
  PACKAGE_JSON_PATH, VERSION_PATH, assertMergedPullRequest, assertPullRequestVersions,
  assertVersionCommit, bumpVersion, loadReleaseState, publishRelease, releaseDecision,
  releaseSubject, updatePackageJsonVersion,
} from './release-versioning.mjs';

const repositoryRoot = fileURLToPath(new URL('..', import.meta.url));

function git(...args) {
  return execFileSync('git', args, {cwd: repositoryRoot, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe']}).trim();
}

function readWorktree(path) {
  const fullPath = resolve(repositoryRoot, path);
  if (path !== VERSION_PATH && !existsSync(fullPath)) {
    return null;
  }
  return readFileSync(fullPath, 'utf8');
}

function hasAt(ref, path) {
  return git('ls-tree', '--name-only', ref, '--', path) === path;
}

function readAt(ref, path) {
  if (path !== VERSION_PATH && !hasAt(ref, path)) {
    return null;
  }
  return execFileSync('git', ['show', `${ref}:${path}`], {
    cwd: repositoryRoot,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  });
}

function stateAt(ref, allowMissing = false) {
  git('rev-parse', '--verify', `${ref}^{commit}`);
  if (!hasAt(ref, VERSION_PATH) && allowMissing) {
    return null;
  }
  return loadReleaseState((path) => readAt(ref, path));
}

function writeGithubOutputs(values) {
  const outputPath = process.env.GITHUB_OUTPUT;
  if (!outputPath) {
    return;
  }
  const lines = Object.entries(values).map(([key, value]) => `${key}=${value}`);
  appendFileSync(outputPath, `${lines.join('\n')}\n`);
}

function assertAncestor(ancestor, descendant) {
  git('merge-base', '--is-ancestor', ancestor, descendant);
}

function option(args, name) {
  const value = args[args.indexOf(name) + 1];
  if (!args.includes(name) || !value || value.startsWith('--')) {
    throw new Error(`Missing ${name}`);
  }
  return value;
}

function findReleaseCommit(number) {
  const subject = releaseSubject(number);
  return git('log', 'HEAD', '--format=%H%x09%s', '--fixed-strings', `--grep=${subject}`)
    .split('\n').find((line) => line.split('\t')[1] === subject)?.split('\t')[0] ?? null;
}

function assertCleanWorktree() {
  if (git('status', '--porcelain')) {
    throw new Error('Release requires a clean worktree');
  }
}

function validateMergedVersions(pr) {
  const decision = releaseDecision(pr.labels);
  const merged = stateAt(pr.merge_commit_sha);
  assertPullRequestVersions({base: stateAt(pr.base.sha, true), current: merged, decision});
  return {decision, merged};
}

async function checkPullRequest(client, number) {
  const pr = await client.getPullRequest(number);
  if (pr.base?.ref !== 'main') {
    throw new Error('Release checks require a main PR');
  }
  if (process.env.GITHUB_EVENT_PATH) {
    const event = JSON.parse(readFileSync(process.env.GITHUB_EVENT_PATH, 'utf8'));
    const snapshot = event.pull_request;
    if (snapshot && (snapshot.head.sha !== pr.head.sha ||
        JSON.stringify(snapshot.labels.map(({name}) => name).sort()) !==
        JSON.stringify(pr.labels.map(({name}) => name).sort()))) {
      console.log('Superseded PR event; the newer event checks the current head and labels.');
      return;
    }
  }
  git('fetch', '--quiet', 'origin', 'main', pr.base.sha);
  const decision = releaseDecision(pr.labels);
  assertPullRequestVersions({
    base: stateAt(pr.base.sha, true),
    current: loadReleaseState(readWorktree),
    decision,
  });
  console.log(`VERSION and release:${decision} are valid.`);
}

async function validateAndPublish(client, pr, sha) {
  if (git('show', '-s', '--format=%s', sha) !== releaseSubject(pr.number)) {
    throw new Error('Unexpected release commit subject');
  }
  assertAncestor(pr.merge_commit_sha, sha);
  assertAncestor(sha, 'origin/main');
  const parents = git('show', '-s', '--format=%P', sha).split(' ').filter(Boolean);
  if (parents.length !== 1) {
    throw new Error('Version commit must have one parent');
  }
  const parent = parents[0];
  const before = stateAt(parent);
  const after = stateAt(sha);
  assertVersionCommit({
    before,
    after,
    changedPaths: git('diff-tree', '--no-commit-id', '--name-only', '-r', sha).split('\n'),
    readBefore: (path) => readAt(parent, path),
    readAfter: (path) => readAt(sha, path),
  });
  const releases = await collectPaginated((page, perPage) => client.listReleases(page, perPage));
  const tag = await publishRelease({client, version: after.version, sha, number: pr.number, releases});
  writeGithubOutputs({
    published: 'true',
    tag,
    version: after.version,
    sha,
  });
  console.log(`Published or verified ${tag} at ${sha}.`);
}

async function releaseMergedPullRequest(client, pr, mergeSha) {
  assertMergedPullRequest(pr, mergeSha);
  const {decision} = validateMergedVersions(pr);
  for (let attempt = 1; attempt <= 3; attempt += 1) {
    git('fetch', '--quiet', 'origin', 'main');
    assertAncestor(mergeSha, 'origin/main');
    // Only the ephemeral Actions checkout may be reset, never a developer checkout.
    if (process.env.GITHUB_ACTIONS !== 'true') {
      throw new Error('Version commits may only be created inside GitHub Actions');
    }
    assertCleanWorktree();
    git('reset', '--hard', 'origin/main');
    const existing = findReleaseCommit(pr.number);
    if (existing) {
      await validateAndPublish(client, pr, existing);
      return;
    }
    if (decision === 'none') {
      writeGithubOutputs({published: 'false'});
      console.log('release:none: no version commit, tag or Release.');
      return;
    }
    const current = loadReleaseState(readWorktree);
    const next = bumpVersion(current.version, decision);
    const filesToStage = [VERSION_PATH];
    writeFileSync(resolve(repositoryRoot, VERSION_PATH), `${next}\n`);
    const packageRaw = readWorktree(PACKAGE_JSON_PATH);
    if (packageRaw !== null) {
      writeFileSync(resolve(repositoryRoot, PACKAGE_JSON_PATH), updatePackageJsonVersion(packageRaw, next));
      filesToStage.push(PACKAGE_JSON_PATH);
    }
    git('add', '--', ...filesToStage);
    git('commit', '-m', releaseSubject(pr.number));
    const sha = git('rev-parse', 'HEAD');
    try {
      git('push', 'origin', 'HEAD:main');
    } catch (error) {
      if (attempt === 3) {
        throw new Error('Unable to push version commit after 3 attempts', {cause: error});
      }
      console.log('main moved or push failed; retrying from latest main.');
      continue;
    }
    await validateAndPublish(client, pr, sha);
    return;
  }
}

export async function main(args = process.argv.slice(2)) {
  const client = new GitHubApiClient({repositoryRoot});
  const repository = client.verifyRepository();
  if (args[0] === 'check') {
    const number = option(args, '--pr');
    releaseSubject(number);
    await checkPullRequest(client, number);
    return;
  }
  if (args[0] !== 'publish') {
    throw new Error('Usage: release.mjs check --pr N | publish [--pr N]');
  }
  let pr;
  if (args.includes('--pr')) {
    const number = option(args, '--pr');
    releaseSubject(number);
    pr = await client.getPullRequest(number);
  } else {
    if (process.env.GITHUB_EVENT_NAME !== 'push' || process.env.GITHUB_REF !== 'refs/heads/main' ||
        !/^[a-f0-9]{40}$/u.test(process.env.GITHUB_SHA ?? '')) {
      throw new Error('Automatic releases require a main push event');
    }
    const sha = process.env.GITHUB_SHA;
    const candidates = await collectPaginated((page, perPage) => client.api('GET',
      `/repos/${repository}/commits/${sha}/pulls?per_page=${perPage}&page=${page}`));
    pr = candidates.find((candidate) => candidate.merged_at && candidate.base?.ref === 'main' && candidate.merge_commit_sha === sha);
    if (!pr) {
      writeGithubOutputs({published: 'false'});
      console.log('Direct push or non-merge commit; no release.');
      return;
    }
    pr = await client.getPullRequest(pr.number);
    assertMergedPullRequest(pr, sha);
  }
  await releaseMergedPullRequest(client, pr, pr.merge_commit_sha);
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  main().catch((error) => {
    console.error(error.message);
    process.exitCode = 1;
  });
}
