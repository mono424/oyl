import assert from 'node:assert/strict';
import { test } from 'node:test';
import { bibtexEntry } from '../../../shared/references.ts';

test('bibtex: "et al." becomes one "others", as a separate author or at the end of one', () => {
  const author = (authors: string) => bibtexEntry({ key: 'k', title: 'T', authors }).match(/author = \{(.*)\}/)?.[1];
  assert.equal(author('Genitsaridi, I.; Tomic, D.; et al.'), 'Genitsaridi, I. and Tomic, D. and others');
  assert.equal(author('Stark et al.'), 'Stark and others');
  assert.equal(author('Padmanabhan, S.; Prakash, J.'), 'Padmanabhan, S. and Prakash, J.');
});

test('bibtex: LaTeX special characters are escaped once, the url stays as it is', () => {
  const entry = bibtexEntry({
    key: 'k',
    title: '50% of H_2O & more',
    venue: 'Lancet Diabetes & Endocrinology, already \\& escaped',
    url: 'https://x.org/a_b%20c',
  });
  assert.match(entry, /50\\% of H\\_2O \\& more/);
  assert.match(entry, /journal = \{Lancet Diabetes \\& Endocrinology, already \\& escaped\}/);
  assert.match(entry, /url = \{https:\/\/x\.org\/a_b%20c\}/);
});
