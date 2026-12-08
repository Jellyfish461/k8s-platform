import type { ThemeConfig } from "antd";

export const theme: ThemeConfig = {
  token: {
    colorPrimary: "#0d5c58",
    colorInfo: "#2f6488",
    colorSuccess: "#2c7354",
    colorWarning: "#b67625",
    colorError: "#b54136",
    colorTextBase: "#17211e",
    colorBgBase: "#f1f2ec",
    colorBgContainer: "#fbfbf6",
    colorBorder: "#cfd4c9",
    colorBorderSecondary: "#e1e4dc",
    borderRadius: 8,
    borderRadiusLG: 12,
    fontFamily:
      '"Manrope Variable", Manrope, "Microsoft YaHei UI", "PingFang SC", "Microsoft YaHei", sans-serif',
    fontSize: 14.5,
    controlHeight: 36,
    boxShadow: "0 8px 30px rgba(23, 33, 30, 0.08)",
    boxShadowSecondary: "0 4px 18px rgba(23, 33, 30, 0.07)",
    wireframe: false,
  },
  components: {
    Button: {
      fontWeight: 600,
      primaryShadow: "none",
      defaultShadow: "none",
      borderRadius: 8,
    },
    Card: {
      borderRadiusLG: 12,
      boxShadowTertiary: "none",
    },
    Table: {
      headerBg: "#f3f4ee",
      headerColor: "#53605a",
      borderColor: "#e0e3da",
      rowHoverBg: "#f5f6f0",
      cellPaddingBlock: 15,
      cellPaddingInline: 14,
    },
    Menu: {
      darkItemBg: "transparent",
      darkSubMenuItemBg: "transparent",
      darkItemSelectedBg: "#243832",
      darkItemHoverBg: "#1e2f2a",
      darkItemColor: "#aeb8b1",
      darkItemSelectedColor: "#f1f3ea",
    },
    Tabs: {
      inkBarColor: "#0d5c58",
      itemSelectedColor: "#17211e",
      itemColor: "#66716b",
      horizontalItemGutter: 24,
    },
    Drawer: {
      colorBgElevated: "#fbfbf6",
    },
    Modal: {
      contentBg: "#fbfbf6",
      headerBg: "#fbfbf6",
    },
    Select: {
      optionSelectedBg: "#e8eeea",
    },
    Segmented: {
      itemSelectedBg: "#fbfbf6",
      trackBg: "#e4e7de",
    },
    Input: {
      activeShadow: "0 0 0 2px rgba(13, 92, 88, 0.12)",
    },
    Tag: {
      defaultBg: "#eceee7",
      defaultColor: "#53605a",
      borderRadiusSM: 2,
    },
  },
};
