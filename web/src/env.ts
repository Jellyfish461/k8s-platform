export const mockEnabled =
  import.meta.env.DEV && import.meta.env.VITE_DISABLE_MOCKS !== "true";

export const environmentLabel =
  import.meta.env.VITE_ENVIRONMENT_LABEL?.trim() || "受管集群";
