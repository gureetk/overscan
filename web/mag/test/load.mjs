// SPDX-License-Identifier: AGPL-3.0-or-later
//
// Loads one of the page's modules into Node.js for a test, with what it
// imports, from the TypeScript sources.

import { transformAsync } from '@babel/core';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { rollup } from 'rollup';

const src = join(dirname(fileURLToPath(import.meta.url)), '..', 'src');

// typescript finds the .ts files that imports name, and strips their types.
const typescript = {
  name: 'typescript',
  resolveId(id, importer) {
    return importer && id.startsWith('.') ? resolve(dirname(importer), id + '.ts') : null;
  },
  async transform(code, id) {
    const out = await transformAsync(code, {
      babelrc: false,
      configFile: false,
      filename: id,
      presets: [['@babel/preset-typescript', {}]],
    });
    return { code: out.code, map: null };
  },
};

/** load returns what the modules of src/ that it names export, as one object. */
export async function load(...names) {
  const bundle = await rollup({
    input: '\0all',
    plugins: [
      {
        name: 'all',
        resolveId(id) {
          return id === '\0all' ? id : id === 'assets' ? '\0assets' : null;
        },
        load(id) {
          // The build gives each file of src/assets a name of its own.
          if (id === '\0assets') {
            return 'export default new Proxy({}, { get: (_, file) => file });';
          }
          return id === '\0all' ? names.map((n) => `export * from ${JSON.stringify(join(src, n + '.ts'))};`).join('\n') : null;
        },
      },
      typescript,
    ],
  });
  const { output } = await bundle.generate({ format: 'es' });
  await bundle.close();
  return import('data:text/javascript;base64,' + Buffer.from(output[0].code).toString('base64'));
}
