import tailwindcss from '@tailwindcss/vite';
import react from '@vitejs/plugin-react';
import path from 'node:path';
import { defineConfig } from 'vite';

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      '@': path.resolve(__dirname, '.'),
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (id.includes('node_modules/react-dom') || id.includes('node_modules/react/')) {
            return 'react-vendor';
          }
          if (id.includes('node_modules/lucide-react')) {
            return 'icons';
          }
          if (
            id.includes('/src/components/OverviewView') ||
            id.includes('/src/components/ApplicationsView') ||
            id.includes('/src/components/ConnectorsView') ||
            id.includes('/src/components/IdentityDirectoryView') ||
            id.includes('/src/components/SecurityPolicyView') ||
            id.includes('/src/components/LoginLabView') ||
            id.includes('/src/components/SdkDocsView') ||
            id.includes('/src/components/DatabaseBackupSection') ||
            id.includes('/src/components/AdminApiTokensSection') ||
            id.includes('/src/components/CollapsibleCodeBlock') ||
            id.includes('/src/components/QrCodeSvg') ||
            id.includes('/src/lib/sdkSources') ||
            id.includes('/src/lib/connectorAutoConfig')
          ) {
            return 'admin-console';
          }
        },
      },
    },
  },
});
