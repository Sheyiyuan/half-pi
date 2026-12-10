import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { loadEnv } from "vite";
import { defineConfig } from "vitest/config";

const sdkSource = decodeURIComponent(new URL("../../packages/face-web-sdk/src/index.ts", import.meta.url).pathname)
  .replace(/^\/(?=[A-Za-z]:\/)/, "");
const appSource = decodeURIComponent(new URL("./src", import.meta.url).pathname)
  .replace(/^\/(?=[A-Za-z]:\/)/, "");

export default defineConfig(({ command, mode }) => {
  const mindProxyTarget = loadEnv(mode, ".", "VITE_").VITE_MIND_PROXY_TARGET;
  return {
    plugins: [tailwindcss(), react()],
    build: {
      outDir: "dist",
      emptyOutDir: true,
      rollupOptions: {
        output: {
          manualChunks: {
            react: ["react", "react-dom/client"],
            markdown: ["marked", "dompurify"],
            "face-sdk": ["@half-pi/face-web-sdk"],
          },
        },
      },
    },
    resolve: {
      alias: {
        "@": appSource,
        ...(command === "serve" ? { "@half-pi/face-web-sdk": sdkSource } : {}),
      },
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
