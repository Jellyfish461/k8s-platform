import "@fontsource-variable/manrope";
import "@fontsource/ibm-plex-mono/400.css";
import "@fontsource/ibm-plex-mono/500.css";
import "antd/dist/reset.css";
import "@/styles/global.css";
import "@/styles/pages.css";
import "@/styles/chat.css";
import "@/features/approvals/approvals.css";
import "@/features/incidents/incidents.css";
import "@/features/inspections/inspections.css";
import "@/features/knowledge/knowledge.css";
import "@/features/guide/guide.css";
import "@/features/settings/settings.css";
import "@/features/targets/targets.css";
import "@/styles/refine.css";

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ConfigProvider } from "antd";
import zhCN from "antd/locale/zh_CN";
import React from "react";
import ReactDOM from "react-dom/client";
import { BrowserRouter } from "react-router-dom";

import { App } from "@/app/App";
import { AuthProvider } from "@/auth/AuthProvider";
import { MockProvider } from "@/api/mock/MockProvider";
import { mockEnabled } from "@/env";
import { theme } from "@/theme";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      retry: 1,
      staleTime: 15_000,
      refetchOnWindowFocus: false,
    },
  },
});

async function enableMocking() {
  if (!mockEnabled) return;
  const { worker } = await import("@/api/mock/browser");
  await worker.start({
    onUnhandledRequest: "bypass",
    serviceWorker: { url: "/mockServiceWorker.js" },
  });
}

void enableMocking().finally(() => {
  ReactDOM.createRoot(document.getElementById("root")!).render(
    <React.StrictMode>
      <ConfigProvider locale={zhCN} theme={theme}>
        <QueryClientProvider client={queryClient}>
          <BrowserRouter>
            <MockProvider>
              <AuthProvider>
                <App />
              </AuthProvider>
            </MockProvider>
          </BrowserRouter>
        </QueryClientProvider>
      </ConfigProvider>
    </React.StrictMode>,
  );
});
