import { createContext, useCallback, useContext, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import cloudLoader from "../assets/yaseir-cloud-loader.svg";
import "./PageLoader.css";

const MIN_VISIBLE_MS = 2600;
const PendingPageLoads = createContext<((delta: number) => void) | null>(null);

function CloudOverlay() {
  const { t } = useTranslation();
  return (
    <div className="yaseir-page-loader" role="status" aria-label={t("pageLoading")}>
      <img src={cloudLoader} alt="" />
    </div>
  );
}

export function PageLoader() {
  const updatePending = useContext(PendingPageLoads);
  useLayoutEffect(() => {
    if (!updatePending) return;
    updatePending(1);
    return () => updatePending(-1);
  }, [updatePending]);
  return updatePending ? null : <CloudOverlay />;
}

export function PageLoaderScope({ children }: { children: ReactNode }) {
  const [pending, setPending] = useState(0);
  const [visible, setVisible] = useState(true);
  const shownAt = useRef<number | null>(null);
  const updatePending = useCallback((delta: number) => {
    setPending((count) => count + delta);
  }, []);

  useLayoutEffect(() => {
    if (!visible) {
      if (pending > 0) setVisible(true);
      return;
    }

    shownAt.current ??= performance.now();
    if (pending > 0) return;

    const remaining = MIN_VISIBLE_MS - (performance.now() - shownAt.current);
    const hide = () => {
      shownAt.current = null;
      setVisible(false);
    };
    if (remaining <= 0) {
      hide();
      return;
    }

    const timer = window.setTimeout(hide, Math.ceil(remaining));
    return () => window.clearTimeout(timer);
  }, [pending, visible]);

  return (
    <PendingPageLoads.Provider value={updatePending}>
      {visible && <CloudOverlay />}
      <div className="yaseir-page-content" inert={visible}>
        {children}
      </div>
    </PendingPageLoads.Provider>
  );
}
