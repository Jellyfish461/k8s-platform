import {
  createContext,
  useCallback,
  useContext,
  useMemo,
  useState,
  type PropsWithChildren,
} from "react";

export interface ChatPageContext {
  type: "incident" | "target" | "inspection" | "knowledge" | "none";
  id?: string;
  label: string;
}

interface ChatUiContextValue {
  open: boolean;
  context: ChatPageContext;
  openChat: (context?: ChatPageContext) => void;
  closeChat: () => void;
  setContext: (context: ChatPageContext) => void;
}

const ChatUiContext = createContext<ChatUiContextValue | null>(null);

export function ChatUiProvider({ children }: PropsWithChildren) {
  const [open, setOpen] = useState(false);
  const [context, setContext] = useState<ChatPageContext>({
    type: "none",
    label: "全局工作台",
  });

  const openChat = useCallback((next?: ChatPageContext) => {
    if (next) setContext(next);
    setOpen(true);
  }, []);

  const closeChat = useCallback(() => setOpen(false), []);

  const value = useMemo(
    () => ({ open, context, openChat, closeChat, setContext }),
    [open, context, openChat, closeChat],
  );

  return <ChatUiContext.Provider value={value}>{children}</ChatUiContext.Provider>;
}

export function useChatUi() {
  const value = useContext(ChatUiContext);
  if (!value) throw new Error("useChatUi must be used inside ChatUiProvider");
  return value;
}
