import assert from 'node:assert/strict';
import {execFileSync} from 'node:child_process';
import {cpSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {test} from 'node:test';
import {runInNewContext} from 'node:vm';
import {
  PACKAGE_JSON_PATH, RELEASE_LABELS, VERSION_PATH, assertMergedPullRequest,
  assertPullRequestVersions, assertVersionCommit, bumpVersion, compareVersions,
  formatTag, loadReleaseState, parsePackageJson, parseTagVersion, parseVersion,
  parseVersionFile, publishRelease, releaseDecision, releaseSubject, updatePackageJsonVersion,
} from '../scripts/release-versioning.mjs';
import {GitHubApiClient, GitHubApiError, collectPaginated} from '../scripts/github-api.mjs';

function makePackageJson(version = '0.2.3', extra = {}) {
  return `${JSON.stringify({name: 'envalign', version, ...extra}, null, 2)}\n`;
}

function reader(version = '0.2.3', packageVersion = version, extra = {}) {
  return (path) => {
    if (path === VERSION_PATH) {
      return `${version}\n`;
    }
    if (path === PACKAGE_JSON_PATH) {
      return packageVersion === null ? null : makePackageJson(packageVersion, extra);
    }
    throw new Error(`Unexpected path: ${path}`);
  };
}

function state(version, packageVersion = version) {
  return loadReleaseState(reader(version, packageVersion));
}

function fakeClient({tag = null, release = null} = {}) {
  const calls = [];
  return {
    calls,
    getTag: async () => tag,
    getReleaseByTag: async () => release,
    createTag: async (...args) => calls.push(['tag', ...args]),
    createRelease: async (body) => calls.push(['release', body]),
  };
}

test('SemVer bumps, tag formatting, ordering and invalid versions', () => {
  assert.deepEqual(parseVersion('0.0.0'), [0, 0, 0]);
  assert.equal(formatTag('0.2.3'), 'v0.2.3');
  assert.equal(parseTagVersion('v0.2.3'), '0.2.3');
  assert.equal(parseTagVersion('0.2.3'), null);
  assert.equal(parseTagVersion('v1.0.0-rc.1'), null);
  assert.equal(bumpVersion('0.2.3', 'major'), '1.0.0');
  assert.equal(bumpVersion('0.2.3', 'minor'), '0.3.0');
  assert.equal(bumpVersion('0.2.3', 'patch'), '0.2.4');
  assert.equal(compareVersions('0.10.0', '0.9.9'), 1);
  assert.equal(compareVersions('0.1.0', '1.0.0'), -1);
  assert.equal(compareVersions('1.0.0', '1.0.0'), 0);
  for (const invalid of ['01.0.0', 'v1.0.0', '1.0', '1.0.0-rc.1', '1.0.0\n', '9007199254740992.0.0']) {
    assert.throws(() => parseVersion(invalid));
  }
  assert.throws(() => bumpVersion('1.0.0', 'none'));
  assert.throws(() => bumpVersion('9007199254740991.0.0', 'major'));
});

test('VERSION and package.json parsing reject malformed content', () => {
  assert.equal(parseVersionFile('0.0.0\n'), '0.0.0');
  assert.equal(parseVersionFile('1.2.3'), '1.2.3');
  for (const invalid of ['', '\n', 'v0.1.0\n', '0.1.0\n\n', ' 0.1.0\n', '0.1.0\r\n']) {
    assert.throws(() => parseVersionFile(invalid));
  }
  assert.equal(parsePackageJson(makePackageJson('0.2.0')).version, '0.2.0');
  assert.equal(updatePackageJsonVersion(makePackageJson('0.2.0'), '0.3.0'), makePackageJson('0.3.0'));
  for (const invalid of ['not json', '[]', '{"version":"v0.2.0"}', '{}']) {
    assert.throws(() => parsePackageJson(invalid));
  }
});

test('exactly one release decision, with unrelated labels allowed', () => {
  for (const label of RELEASE_LABELS) {
    assert.equal(releaseDecision(['bug', {name: label}]), label.slice(8));
  }
  for (const labels of [[], ['release:patch', 'release:none'], ['release:patch', 'release:minor'],
    ['release:cli:patch'], ['major'], ['major', 'release:none']]) {
    assert.throws(() => releaseDecision(labels));
  }
});

test('PR version edits, package.json drift and non-none initial VERSION registration are blocked', () => {
  const base = state('0.2.3', '0.2.3');
  assertPullRequestVersions({base, current: state('0.2.3', '0.2.3'), decision: 'patch'});
  assertPullRequestVersions({base: state('0.2.3', null), current: state('0.2.3', '0.2.3'), decision: 'minor'});
  assert.throws(() => assertPullRequestVersions({base, current: state('0.2.4', '0.2.4'), decision: 'patch'}));
  assert.throws(() => assertPullRequestVersions({base, current: state('0.2.3', '0.2.4'), decision: 'patch'}));
  assert.throws(() => assertPullRequestVersions({base: state('0.2.3', null), current: state('0.2.3', '0.2.4'), decision: 'minor'}));
  assert.throws(() => assertPullRequestVersions({base: null, current: base, decision: 'patch'}));
  assertPullRequestVersions({base: null, current: base, decision: 'none'});
});

test('merged PR identity and release commit subject are checked', () => {
  const pr = {merged_at: 'now', base: {ref: 'main', sha: 'base'}, merge_commit_sha: 'merge'};
  assertMergedPullRequest(pr, 'merge');
  for (const invalid of [{...pr, merged_at: null}, {...pr, base: {ref: 'other'}}, {...pr, merge_commit_sha: 'different'}]) {
    assert.throws(() => assertMergedPullRequest(invalid, 'merge'));
  }
  assert.equal(releaseSubject(42), 'chore(release): PR #42 버전 갱신');
  for (const invalid of ['0', '-1', '1;rm', undefined]) {
    assert.throws(() => releaseSubject(invalid));
  }
});

test('publish commit validates synchronized VERSION and package.json bumps and legacy VERSION-only commits', () => {
  const legacyOptions = {
    before: state('0.2.3', null),
    after: state('0.2.4', null),
    changedPaths: [VERSION_PATH],
    readBefore: reader('0.2.3', null),
    readAfter: reader('0.2.4', null),
  };
  assertVersionCommit(legacyOptions);
  assert.throws(() => assertVersionCommit({...legacyOptions, changedPaths: [VERSION_PATH, 'README.md']}));
  assert.throws(() => assertVersionCommit({...legacyOptions, changedPaths: []}));
  assert.throws(() => assertVersionCommit({...legacyOptions, after: state('0.2.5', null)}));
  assert.throws(() => assertVersionCommit({...legacyOptions, readAfter: () => '0.2.4'}));

  const syncedOptions = {
    before: state('0.2.3', '0.2.3'),
    after: state('0.2.4', '0.2.4'),
    changedPaths: [VERSION_PATH, PACKAGE_JSON_PATH],
    readBefore: reader('0.2.3', '0.2.3'),
    readAfter: reader('0.2.4', '0.2.4'),
  };
  assertVersionCommit(syncedOptions);
  assert.throws(() => assertVersionCommit({...syncedOptions, changedPaths: [VERSION_PATH]}));
  assert.throws(() => assertVersionCommit({
    ...syncedOptions,
    readAfter: reader('0.2.4', '0.2.4', {description: 'sneaky change'}),
  }));
});

test('tag collision is fatal before any writes', async () => {
  const client = fakeClient({tag: 'other'});
  await assert.rejects(publishRelease({client, sha: 'expected', version: '0.2.4', number: 42, releases: []}), /collision/u);
  assert.deepEqual(client.calls, []);
});

test('partial publish recovery, idempotency and latest version ordering with v-prefix tags', async () => {
  const options = {sha: 'expected', version: '0.2.4', number: 42, releases: []};
  const fresh = fakeClient();
  await publishRelease({...options, client: fresh});
  assert.deepEqual(fresh.calls[0], ['tag', 'v0.2.4', 'expected']);
  assert.equal(fresh.calls[1][1].tag_name, 'v0.2.4');
  assert.equal(fresh.calls[1][1].name, 'v0.2.4');
  assert.equal(fresh.calls[1][1].make_latest, 'true');

  const partial = fakeClient({tag: 'expected'});
  await publishRelease({...options, client: partial, releases: [{tag_name: 'v0.3.0'}]});
  assert.equal(partial.calls.length, 1);
  assert.equal(partial.calls[0][1].make_latest, 'false');

  const complete = fakeClient({tag: 'expected', release: {draft: false, prerelease: false}});
  await publishRelease({...options, client: complete});
  assert.deepEqual(complete.calls, []);

  await assert.rejects(publishRelease({...options, client: fakeClient({tag: 'expected', release: {draft: true}})}));
});

test('API verifies repository identity, preserves request JSON and handles 404 only', async () => {
  const run = (_command, args, options) => {
    if (args[0] === 'auth') {
      return '';
    }
    if (args[0] === 'repo') {
      return '17-sss/envalign\n';
    }
    assert.equal(options.input, JSON.stringify({name: 'release:patch'}));
    return '{}';
  };
  const client = new GitHubApiClient({repositoryRoot: '.', run, environment: {GITHUB_REPOSITORY: '17-sss/envalign'}});
  client.verifyRepository();
  await client.createLabel({name: 'release:patch'});
  assert.throws(
    () => new GitHubApiClient({repositoryRoot: '.', run, environment: {GITHUB_REPOSITORY: 'other/repo'}}).verifyRepository(),
    /mismatch/u,
  );
  client.api = () => {
    throw new GitHubApiError('missing', 404);
  };
  assert.equal(await client.getTag('v1.0.0'), null);
  assert.equal(await client.getReleaseByTag('v1.0.0'), null);
  client.api = () => {
    throw new GitHubApiError('denied', 403);
  };
  await assert.rejects(client.getTag('v1.0.0'));
  const pages = await collectPaginated((page) => page === 1 ? [1, 2] : [3], {perPage: 2});
  assert.deepEqual(pages, [1, 2, 3]);
});

function integrationFixture(t) {
  const root = mkdtempSync(join(tmpdir(), 'envalign-release-test-'));
  t.after(() => rmSync(root, {recursive: true, force: true}));
  const bare = join(root, 'remote.git');
  const cwd = join(root, 'checkout');
  const outputPath = join(root, 'github-output.txt');
  const runGit = (...args) => execFileSync('git', args, {cwd, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe']}).trim();
  mkdirSync(cwd);
  execFileSync('git', ['init', '--bare', '--initial-branch=main', bare], {stdio: 'ignore'});
  runGit('init', '--initial-branch=main');
  runGit('config', 'user.name', 'Release Test');
  runGit('config', 'user.email', 'release-test@example.invalid');
  runGit('remote', 'add', 'origin', bare);
  mkdirSync(join(cwd, 'scripts'));
  for (const name of ['release.mjs', 'release-versioning.mjs', 'github-api.mjs']) {
    cpSync(resolve('scripts', name), join(cwd, 'scripts', name));
  }
  writeFileSync(join(cwd, VERSION_PATH), '0.2.3\n');
  writeFileSync(join(cwd, PACKAGE_JSON_PATH), makePackageJson('0.2.3'));
  runGit('add', '.');
  runGit('commit', '-m', 'chore: baseline');
  const base = runGit('rev-parse', 'HEAD');
  writeFileSync(join(cwd, 'change.txt'), 'product change\n');
  runGit('add', '.');
  runGit('commit', '-m', 'feat: merged product PR');
  const merge = runGit('rev-parse', 'HEAD');
  runGit('push', '-u', 'origin', 'main');
  const dataPath = join(root, 'github.json');
  const bin = join(root, 'bin');
  mkdirSync(bin);
  const script = `#!/usr/bin/env node
const fs = require('node:fs');
const args = process.argv.slice(2);
const path = process.env.FAKE_GITHUB;
const data = JSON.parse(fs.readFileSync(path, 'utf8'));
let result = {};
if (args[0] === 'repo') { process.stdout.write('17-sss/envalign'); process.exit(0); }
if (args[0] === 'auth') { process.exit(0); }
const method = args[args.indexOf('--method') + 1];
const endpoint = args[args.indexOf('--method') + 2];
const body = args.includes('--input') ? JSON.parse(fs.readFileSync(0, 'utf8')) : null;
if (endpoint.includes('/pulls/')) { result = data.pr; }
else if (endpoint.includes('/commits/')) { result = data.direct ? [] : [data.pr]; }
else if (endpoint.includes('/git/ref/tags/')) { if (!data.tag) { console.error('HTTP 404'); process.exit(1); } result = {object:{sha:data.tag}}; }
else if (endpoint.includes('/releases/tags/')) { if (!data.release) { console.error('HTTP 404'); process.exit(1); } result = data.release; }
else if (method === 'POST' && endpoint.endsWith('/git/refs')) { data.tag = body.sha; data.tagName = body.ref; data.tagWrites += 1; }
else if (method === 'POST' && endpoint.endsWith('/releases')) { data.release = body; data.releaseWrites += 1; }
else if (endpoint.includes('/releases?')) { result = data.release ? [data.release] : []; }
else { throw new Error('Unexpected API ' + endpoint); }
fs.writeFileSync(path, JSON.stringify(data));
process.stdout.write(JSON.stringify(result));
`;
  writeFileSync(join(bin, 'gh'), script, {mode: 0o755});
  const data = {
    pr: {
      number: 42,
      merged_at: 'now',
      base: {ref: 'main', sha: base},
      head: {sha: merge},
      merge_commit_sha: merge,
      labels: [{name: 'release:patch'}],
    },
    tag: null,
    tagName: null,
    release: null,
    tagWrites: 0,
    releaseWrites: 0,
  };
  const save = () => writeFileSync(dataPath, JSON.stringify(data));
  save();
  const env = {
    ...process.env,
    PATH: `${bin}:${process.env.PATH}`,
    FAKE_GITHUB: dataPath,
    GITHUB_ACTIONS: 'true',
    GITHUB_REPOSITORY: '17-sss/envalign',
    GITHUB_EVENT_NAME: 'push',
    GITHUB_REF: 'refs/heads/main',
    GITHUB_SHA: merge,
    GITHUB_OUTPUT: outputPath,
  };
  delete env.GITHUB_EVENT_PATH;
  return {
    root,
    cwd,
    outputPath,
    runGit,
    merge,
    data,
    save,
    github: () => JSON.parse(readFileSync(dataPath, 'utf8')),
    outputs: () => {
      const raw = readFileSync(outputPath, 'utf8').trim();
      return Object.fromEntries(raw.split('\n').filter(Boolean).map((line) => {
        const index = line.indexOf('=');
        return [line.slice(0, index), line.slice(index + 1)];
      }));
    },
    run: (args = ['publish'], extraEnv = {}) => {
      writeFileSync(outputPath, '');
      return execFileSync(process.execPath, ['scripts/release.mjs', ...args], {
        cwd,
        env: {...env, ...extraEnv},
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
      });
    },
  };
}

test('real git integration: merged release bumps VERSION and package.json, outputs metadata, and retry does not bump again', (t) => {
  const fixture = integrationFixture(t);
  fixture.run();
  const sha = fixture.runGit('rev-parse', 'HEAD');
  assert.notEqual(sha, fixture.merge);
  assert.equal(fixture.github().tag, sha);
  assert.equal(fixture.github().tagName, 'refs/tags/v0.2.4');
  assert.equal(fixture.github().release.tag_name, 'v0.2.4');
  assert.equal(readFileSync(join(fixture.cwd, VERSION_PATH), 'utf8'), '0.2.4\n');
  assert.equal(JSON.parse(readFileSync(join(fixture.cwd, PACKAGE_JSON_PATH), 'utf8')).version, '0.2.4');
  assert.deepEqual(fixture.outputs(), {
    published: 'true',
    tag: 'v0.2.4',
    version: '0.2.4',
    sha,
  });
  fixture.run();
  fixture.run(['publish', '--pr', '42']);
  assert.equal(fixture.runGit('rev-parse', 'HEAD'), sha);
  assert.equal(fixture.github().tagWrites, 1);
  assert.equal(fixture.github().releaseWrites, 1);
  assert.equal(fixture.outputs().published, 'true');
});

test('real git integration: release:none and direct pushes create no artifacts and output published=false', (t) => {
  const fixture = integrationFixture(t);
  fixture.data.pr.labels = [{name: 'release:none'}];
  fixture.save();
  fixture.run();
  assert.equal(fixture.runGit('rev-parse', 'HEAD'), fixture.merge);
  assert.equal(fixture.github().tagWrites, 0);
  assert.equal(fixture.outputs().published, 'false');
  fixture.data.pr.labels = [{name: 'release:patch'}];
  fixture.data.direct = true;
  fixture.save();
  fixture.run();
  assert.equal(fixture.github().tagWrites, 0);
  assert.equal(fixture.outputs().published, 'false');
});

test('real git integration: local publication and dirty Actions checkout are refused', (t) => {
  const fixture = integrationFixture(t);
  assert.throws(() => fixture.run(['publish'], {GITHUB_ACTIONS: ''}));
  writeFileSync(join(fixture.cwd, 'untracked.txt'), 'user change\n');
  assert.throws(() => fixture.run());
  assert.equal(fixture.runGit('rev-parse', 'HEAD'), fixture.merge);
});

test('real git integration: interrupted tag-only publish recovers without another bump', (t) => {
  const fixture = integrationFixture(t);
  fixture.run();
  const sha = fixture.runGit('rev-parse', 'HEAD');
  const published = fixture.github();
  published.release = null;
  writeFileSync(join(fixture.root, 'github.json'), JSON.stringify(published));
  fixture.run(['publish', '--pr', '42']);
  assert.equal(fixture.runGit('rev-parse', 'HEAD'), sha);
  assert.equal(fixture.github().tagWrites, 1);
  assert.equal(fixture.github().releaseWrites, 2);
});

test('real git integration: rejected push retries without a duplicate bump', (t) => {
  const fixture = integrationFixture(t);
  const marker = join(fixture.root, 'push-attempt');
  writeFileSync(
    join(fixture.cwd, '.git/hooks/pre-push'),
    `#!/bin/sh\nif [ ! -f "${marker}" ]; then touch "${marker}"; exit 1; fi\n`,
    {mode: 0o755},
  );
  fixture.run();
  assert.equal(fixture.github().release.tag_name, 'v0.2.4');
  assert.equal(fixture.runGit('log', '--format=%s').split('\n').filter((subject) => subject === releaseSubject(42)).length, 1);
});

test('real git integration: PR checks reject manual VERSION or package.json edits and defer stale label events', (t) => {
  const fixture = integrationFixture(t);
  fixture.run(['check', '--pr', '42']);
  writeFileSync(join(fixture.cwd, VERSION_PATH), '0.2.4\n');
  assert.throws(() => fixture.run(['check', '--pr', '42']));
  writeFileSync(join(fixture.cwd, VERSION_PATH), '0.2.3\n');
  writeFileSync(join(fixture.cwd, PACKAGE_JSON_PATH), makePackageJson('0.2.4'));
  assert.throws(() => fixture.run(['check', '--pr', '42']));
  writeFileSync(join(fixture.cwd, PACKAGE_JSON_PATH), makePackageJson('0.2.3'));
  const eventPath = join(fixture.root, 'event.json');
  writeFileSync(eventPath, JSON.stringify({pull_request: {...fixture.data.pr, labels: []}}));
  const output = fixture.run(['check', '--pr', '42'], {GITHUB_EVENT_PATH: eventPath});
  assert.match(output, /Superseded PR event/u);
});

test('real VERSION, package.json and workflows preserve release automation boundaries', () => {
  const current = loadReleaseState();
  assert.equal(parseVersion(current.version).length, 3);
  assert.equal(current.packageVersion, current.version);

  const publish = readFileSync('.github/workflows/release-publish.yml', 'utf8');
  assert.match(publish, /queue: max/u);
  assert.match(publish, /cancel-in-progress: false/u);
  assert.match(publish, /contents: write/u);
  assert.match(publish, /node scripts\/release\.mjs publish/u);
  assert.match(publish, /node scripts\/build-release-assets\.mjs/u);
  assert.match(publish, /gh release upload "\$\{\{? ?RELEASE_TAG ?\}\}?" dist\/release\/\* --clobber/u);
  assert.match(publish, /node scripts\/verify-release-assets\.mjs/u);

  const npmPublish = readFileSync('.github/workflows/publish-npm.yml', 'utf8');
  assert.match(npmPublish, /contents: read/u);
  assert.match(npmPublish, /id-token: write/u);
  assert.match(npmPublish, /npm publish --access public --provenance/u);
  assert.match(npmPublish, /node scripts\/verify-release-assets\.mjs/u);
  assert.match(npmPublish, /node scripts\/pack-check\.mjs/u);
  assert.doesNotMatch(npmPublish, /NPM_TOKEN/u);

  const check = readFileSync('.github/workflows/release-check.yml', 'utf8');
  assert.match(check, /contents: read/u);
  assert.doesNotMatch(check, /pull_request_target/u);
  assert.match(check, /opened, synchronize, labeled, unlabeled, reopened/u);

  const labels = readFileSync('.github/workflows/release-labels.yml', 'utf8');
  assert.match(labels, /issues: write/u);
  assert.match(labels, /node scripts\/release-labels\.mjs --apply/u);

  const ci = readFileSync('.github/workflows/ci.yml', 'utf8');
  assert.match(ci, /node --test tests\/\*\.test\.mjs/u);
  assert.match(ci, /node scripts\/pack-check\.mjs/u);
  assert.match(ci, /go vet \.\/\.\.\./u);
  assert.match(ci, /go test -race \.\/\.\.\./u);
  assert.match(ci, /go build \.\/cmd\/envalign/u);
});

test('CI label events skip checks without cancelling unrelated in-progress work', () => {
  const ci = readFileSync('.github/workflows/ci.yml', 'utf8');
  const condition = /    if: >-\n((?:      .*\n)+)/u.exec(ci)?.[1]
    .replace('github.event.pull_request.labels.*.name', 'github.event.pull_request.labels.map(label => label.name)');
  const group = /group: (.+)/u.exec(ci)?.[1];
  assert.ok(condition && group);
  const cases = [
    {event: 'pull_request', action: 'opened', labels: [], expected: true, sharedGroup: true},
    {event: 'pull_request', action: 'synchronize', labels: ['ci:skip'], expected: false, sharedGroup: true},
    {event: 'pull_request', action: 'labeled', label: 'ci:skip', labels: ['ci:skip'], expected: false, sharedGroup: true},
    {event: 'pull_request', action: 'unlabeled', label: 'ci:skip', labels: [], expected: true, sharedGroup: true},
    {event: 'pull_request', action: 'labeled', label: 'release:none', labels: ['release:none'], expected: false, sharedGroup: false},
    {event: 'pull_request', action: 'unlabeled', label: 'release:patch', labels: [], expected: false, sharedGroup: false},
    {event: 'push', labels: [], expected: true, sharedGroup: true},
  ];
  for (const spec of cases) {
    const context = {
      github: {
        event_name: spec.event,
        run_id: 999,
        ref: 'refs/heads/main',
        event: {
          action: spec.action,
          label: {name: spec.label},
          pull_request: {number: 42, labels: spec.labels.map((name) => ({name}))},
        },
      },
      contains: (values, value) => values.includes(value),
    };
    assert.equal(runInNewContext(condition, context), spec.expected, JSON.stringify(spec));
    const actualGroup = group.replace(/\$\{\{(.*?)\}\}/gu, (_, expression) => runInNewContext(expression, context));
    assert.equal(actualGroup, `envalign-ci-42-${spec.sharedGroup ? 'check' : '999'}`, JSON.stringify(spec));
  }
  assert.doesNotMatch(readFileSync('.github/workflows/release-check.yml', 'utf8'), /ci:skip/u);
  assert.equal(releaseDecision([{name: 'ci:skip'}, {name: 'release:none'}]), 'none');
});
