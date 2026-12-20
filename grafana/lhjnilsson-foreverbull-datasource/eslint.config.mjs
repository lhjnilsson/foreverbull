import grafanaConfig from '@grafana/eslint-config';
import { includeIgnoreFile } from 'eslint/config';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const rootDir = path.dirname(fileURLToPath(import.meta.url));
const pkg = JSON.parse(readFileSync(path.join(rootDir, 'package.json'), 'utf8'));

export default [
  includeIgnoreFile(path.join(rootDir, '.gitignore')),
  ...grafanaConfig,
  {
    settings: {
      react: {
        // "detect" calls context.getFilename(), which ESLint 10 removed.
        version: pkg.dependencies.react,
      },
    },
  },
  {
    files: ['**/*.{js,jsx,ts,tsx}'],
    rules: {
      'react/prop-types': 'off',
    },
  },
  {
    files: ['src/**/*.{ts,tsx}'],
    languageOptions: {
      parserOptions: {
        projectService: true,
        tsconfigRootDir: rootDir,
      },
    },
    rules: {
      // eslint-plugin-deprecation peers stop at ESLint 8 and TypeScript 5.
      '@typescript-eslint/no-deprecated': 'warn',
    },
  },
  {
    files: ['tests/**/*'],
    rules: {
      'react-hooks/rules-of-hooks': 'off',
    },
  },
];
