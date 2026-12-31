import assert from 'node:assert/strict';
import test from 'node:test';
import { extract, parseReference } from './regions.mjs';

const source = `package x

func ExampleClient_Rates() {
	// region: call
	if ok {
		run()
	}
	// endregion
	done()
}
`;

test('a region loses its markers and the tabs all its lines share', () => {
  assert.equal(extract(source, 'call', 'x.go'), 'if ok {\n\trun()\n}');
});

test('the name of a function stands for its body', () => {
  assert.equal(extract(source, 'ExampleClient_Rates', 'x.go'), 'if ok {\n\trun()\n}\ndone()');
});

test('an unknown name and a region left open are errors', () => {
  assert.throws(() => extract(source, 'other', 'x.go'), /no region "other"/);
  assert.throws(() => extract('// region: a\n', 'a', 'x.go'), /never closed/);
});

test('a reference is a Go file below the repository root', () => {
  assert.deepEqual(parseReference('examples/docs/bank_test.go#convert'), {
    path: 'examples/docs/bank_test.go', file: 'bank_test.go', region: 'convert',
  });
  for (const bad of ['../x.go', '/etc/x.go', 'examples/x.rs']) assert.throws(() => parseReference(bad), /bad example/);
});
