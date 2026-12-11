import { Navigate, Route, Routes } from "react-router-dom";

import { RequireAuth, RequireRole } from "@/auth/RequireAuth";
import { ChatUiProvider } from "@/features/chat/ChatContext";
import { ChatDrawer } from "@/features/chat/ChatDrawer";
import { ApprovalQueuePage } from "@/features/approvals/ApprovalQueuePage";
import { IncidentDetailPage } from "@/features/incidents/IncidentDetailPage";
import { IncidentListPage } from "@/features/incidents/IncidentListPage";
import { InspectionDetailPage } from "@/features/inspections/InspectionDetailPage";
import { InspectionListPage } from "@/features/inspections/InspectionListPage";
import { KnowledgePage } from "@/features/knowledge/KnowledgePage";
import { GuidePage } from "@/features/guide/GuidePage";
import { SettingsPage } from "@/features/settings/SettingsPage";
import { TargetsPage } from "@/features/targets/TargetsPage";

import { AppShell } from "./AppShell";
import { LoginPage } from "./LoginPage";
import { NotFoundPage } from "./NotFoundPage";

export function App() {
  return (
    <ChatUiProvider>
      <Routes>
        <Route path="/login" element={<LoginPage />} />
        <Route
          element={
            <RequireAuth>
              <AppShell />
            </RequireAuth>
          }
        >
          <Route index element={<Navigate to="/incidents" replace />} />
          <Route path="/incidents" element={<IncidentListPage />} />
          <Route path="/incidents/:incidentId" element={<IncidentDetailPage />} />
          <Route
            path="/approvals"
            element={
              <RequireRole roles={["admin", "approver"]}>
                <ApprovalQueuePage />
              </RequireRole>
            }
          />
          <Route
            path="/settings"
            element={
              <RequireRole roles={["admin"]}>
                <SettingsPage />
              </RequireRole>
            }
          />
          <Route path="/inspections" element={<InspectionListPage />} />
          <Route
            path="/inspections/:reportId"
            element={<InspectionDetailPage />}
          />
          <Route path="/knowledge" element={<KnowledgePage />} />
          <Route path="/guide" element={<GuidePage />} />
          <Route path="/targets" element={<TargetsPage />} />
          <Route path="*" element={<NotFoundPage />} />
        </Route>
      </Routes>
      <ChatDrawer />
    </ChatUiProvider>
  );
}
