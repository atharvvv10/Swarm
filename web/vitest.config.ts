import { defineConfig } from 'vitest/config'

// Kept separate from vite.config.ts so the React plugin's Vite 6 types do not
// conflict with the Vite version bundled by Vitest.
export default defineConfig({
  test: {
    environment: 'jsdom',
    globals: true,
    include: ['tests/**/*.test.ts', 'src/**/*.test.ts'],
  },
})
