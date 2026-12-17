import {fileURLToPath} from 'node:url';
import {GitHubApiClient, collectPaginated} from './github-api.mjs';
import {RELEASE_LABELS} from './release-versioning.mjs';

const marker = '[managed:envalign-release:v1]';
const legacyMarkers = ['[managed:envkeep-release:v1]'];
const isManaged = (description) =>
  typeof description === 'string' && [marker, ...legacyMarkers].some((prefix) => description.startsWith(prefix));
const client = new GitHubApiClient({repositoryRoot: fileURLToPath(new URL('..', import.meta.url))});
client.verifyRepository();
const existing = await collectPaginated((page, perPage) => client.listLabels(page, perPage));
const colors = ['d73a4a', 'a2eeef', '0075ca', 'ededed'];
const labels = RELEASE_LABELS.map((name, index) => ({
  name,
  color: colors[index],
  description: `${marker} ${name === 'release:none' ? 'No product release' : `Envalign ${name.slice(8)} version bump`}`,
}));
labels.push({
  name: 'ci:skip',
  color: 'fbca04',
  description: `${marker} Skip PR CI; keep release validation`,
});
const apply = process.argv.includes('--apply');

for (const label of labels) {
  const {name} = label;
  const current = existing.find((candidate) => candidate.name.toLowerCase() === name);
  if (current && !isManaged(current.description)) {
    throw new Error(`Unmanaged label ${name} already exists; inspect ownership before changing it`);
  }
  if (!current) {
    console.log(`${apply ? 'Creating' : 'Would create'} ${name}`);
    if (apply) {
      await client.createLabel(label);
    }
  } else if (current.description !== label.description || current.color !== label.color) {
    console.log(`${apply ? 'Updating' : 'Would update'} ${name}`);
    if (apply) {
      await client.updateLabel(current.name, label);
    }
  }
}
