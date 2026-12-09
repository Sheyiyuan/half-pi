import react from "@vitejs/plugin-react";
import { loadEnv } from "vite";
import { defineConfig } from "vitest/config";

const sdkSource = decodeURIComponent(new URL("../../packages/face-web-sdk/src/index.ts", import.meta.url).pathname)
  .replace(/^\/(?=[A-Za-z]:\/)/, "");

export default defineConfig(({ command, mode }) => {
  const mindProxyTarget = loadEnv(mode, ".", "VITE_").VITE_MIND_PROXY_TARGET;
  return {
    plugins: [react()],
    build: {
      outDir: "dist",
      emptyOutDir: true,
      rollupOptions: { output: { manualChunks: { markdown: ["marked", "dompurify"] } } },
    },
    resolve: {
      alias: command === "serve" ? [{
        find: "@half-pi/face-web-sdk",
        replacement: sdkSource,
      }] : [],
    },
    server: {
      fs: {
        allow: ["../..", "../../../assets/readme"],
      },
      ...(mindProxyTarget ? {
        proxy: {
          "/api/v1": {
            target: mindProxyTarget,
            changeOrigin: true,
            secure: false,
          },
        },
      } : {}),
    },
    test: {
      environment: "jsdom",
      setupFiles: ["./src/__tests__/setup.ts"],
    },
  };
});
