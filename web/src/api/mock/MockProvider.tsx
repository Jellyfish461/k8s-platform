import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type PropsWithChildren,
} from "react";

import { operations, type OperationId } from "@/api/generated/operations";
import { mockEnabled } from "@/env";

export type MockDataState = "normal" | "empty" | "loading" | "error";

interface MockSettings {
  disabled: OperationId[];
  state: MockDataState;
}

interface MockContextValue extends MockSettings {
  isMocked: (operationId: OperationId) => boolean;
  setMocked: (operationId: OperationId, enabled: boolean) => void;
  setAllMocked: (enabled: boolean) => void;
  setState: (state: MockDataState) => void;
  allMocked: boolean;
  noneMocked: boolean;
  operations: typeof operations;
}

const STORAGE_KEY = "kubesignal.mock-settings.v2";
export const REAL_SLICE_OPERATIONS: OperationId[] = [
  "login",
  "getCurrentUser",
  "logout",
  "listIncidents",
  "getIncident",
  "listTargets",
  "getTarget",
  "createTarget",
  "updateTarget",
  "deleteTarget",
  "testTargetConnection",
  "getTargetStatus",
  "getIncidentLogs",
  "getIncidentMetrics",
  "listInspectionReports",
  "getInspectionReport",
];
const defaultSettings: MockSettings = mockEnabled
  ? {
      disabled: REAL_SLICE_OPERATIONS,
      state: "normal",
    }
  : {
      disabled: operations.map((operation) => operation.operationId),
      state: "normal",
    };
const MockContext = createContext<MockContextValue | null>(null);

function readSettings(): MockSettings {
  if (!mockEnabled) return defaultSettings;
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (!raw) return defaultSettings;
    const parsed = JSON.parse(raw) as Partial<MockSettings>;
    return {
      disabled: Array.isArray(parsed.disabled)
        ? (parsed.disabled as OperationId[])
        : [],
      state:
        parsed.state === "empty" ||
        parsed.state === "loading" ||
        parsed.state === "error"
          ? parsed.state
          : "normal",
    };
  } catch {
    return defaultSettings;
  }
}

export function MockProvider({ children }: PropsWithChildren) {
  const [settings, setSettings] = useState<MockSettings>(readSettings);

  useEffect(() => {
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify(settings));
  }, [settings]);

  const setMocked = useCallback((operationId: OperationId, enabled: boolean) => {
    setSettings((current) => {
      const without = current.disabled.filter((id) => id !== operationId);
      return {
        ...current,
        disabled: enabled ? without : [...without, operationId],
      };
    });
  }, []);

  const setAllMocked = useCallback((enabled: boolean) => {
    setSettings((current) => ({
      ...current,
      disabled: enabled
        ? []
        : operations.map((operation) => operation.operationId),
    }));
  }, []);

  const setState = useCallback((state: MockDataState) => {
    setSettings((current) => ({ ...current, state }));
  }, []);

  const value = useMemo<MockContextValue>(() => {
    const disabled = new Set(settings.disabled);
    return {
      ...settings,
      isMocked: (operationId) => !disabled.has(operationId),
      setMocked,
      setAllMocked,
      setState,
      allMocked: settings.disabled.length === 0,
      noneMocked:
        settings.disabled.length === operations.length && operations.length > 0,
      operations,
    };
  }, [settings, setMocked, setAllMocked, setState]);

  return <MockContext.Provider value={value}>{children}</MockContext.Provider>;
}

export function useMockSettings() {
  const value = useContext(MockContext);
  if (!value) throw new Error("useMockSettings must be used inside MockProvider");
  return value;
}

export function readMockSettingsForWorker(): MockSettings {
  return readSettings();
}
