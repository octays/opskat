import { useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { PanelLeftClose, PanelLeftOpen, RefreshCw } from "lucide-react";
import { Button, cn, useResizeHandle } from "@opskat/ui";

/** Shared sidebar width range (px) for every data panel. */
const SIDEBAR_MIN_WIDTH = 160;
const SIDEBAR_MAX_WIDTH = 420;
const SIDEBAR_DEFAULT_WIDTH = 220;

export interface PanelSidebarProps {
  /**
   * Panel kind (`database`, `redis`, `mongodb`, ...). The dragged width is persisted per panel kind
   * under `${panelType}_sidebar_width`, so every tab of one kind shares one width; the hidden flag
   * lives under `${panelType}_sidebar_hidden` the same way.
   */
  panelType: string;
  /** Header title, left-aligned (≥12px). */
  title: ReactNode;
  /** Header icon actions, right-aligned; build the refresh one with `<SidebarRefreshButton>`. */
  actions?: ReactNode;
  /** Filter box shown under the header. Pass it only for panels that already filter; omit it otherwise. */
  filter?: ReactNode;
  /** Sidebar content (tree / list / load states), laid out below the header and filter. */
  children: ReactNode;
}

/**
 * Left sidebar shell shared by the data panels (docs/DESIGN.md §7): title + icon actions header,
 * optional filter row, scrolling content slot and the drag handle. It renders the sidebar *and* its
 * drag handle as two siblings, so place it directly inside the panel's horizontal flex row, before
 * the content area. The header's collapse button hides the whole sidebar (content takes the full
 * width); a slim strip stays at the left edge to bring it back.
 */
export function PanelSidebar({ panelType, title, actions, filter, children }: PanelSidebarProps) {
  const { t } = useTranslation();
  const sidebarRef = useRef<HTMLDivElement>(null);
  const [hidden, setHidden] = useState(() => localStorage.getItem(`${panelType}_sidebar_hidden`) === "1");
  const { size, isResizing, handleMouseDown } = useResizeHandle({
    defaultSize: SIDEBAR_DEFAULT_WIDTH,
    minSize: SIDEBAR_MIN_WIDTH,
    maxSize: SIDEBAR_MAX_WIDTH,
    storageKey: `${panelType}_sidebar_width`,
    targetRef: sidebarRef,
  });

  const toggleHidden = () =>
    setHidden((prev) => {
      localStorage.setItem(`${panelType}_sidebar_hidden`, prev ? "0" : "1");
      return !prev;
    });

  if (hidden) {
    return (
      <div className="flex h-full shrink-0 items-start justify-center border-r border-border bg-sidebar py-1.5">
        <Button
          variant="ghost"
          size="icon"
          className="h-6 w-5"
          onClick={toggleHidden}
          title={t("panel.showSidebar")}
          aria-label={t("panel.showSidebar")}
        >
          <PanelLeftOpen className="h-3.5 w-3.5" />
        </Button>
      </div>
    );
  }

  return (
    <>
      <div
        ref={sidebarRef}
        data-testid={`${panelType}-sidebar`}
        className="flex h-full shrink-0 flex-col overflow-hidden border-r border-border bg-sidebar"
        style={{ width: size }}
      >
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border px-2 py-1.5">
          <span className="truncate text-xs font-semibold uppercase tracking-wider text-muted-foreground">{title}</span>
          <div className="flex shrink-0 items-center gap-0.5">
            {actions}
            <Button
              variant="ghost"
              size="icon"
              className="h-6 w-6"
              onClick={toggleHidden}
              title={t("panel.hideSidebar")}
              aria-label={t("panel.hideSidebar")}
            >
              <PanelLeftClose className="h-3.5 w-3.5" />
            </Button>
          </div>
        </div>
        {filter && <div className="shrink-0 border-b border-border px-2 py-1.5">{filter}</div>}
        <div className="flex min-h-0 flex-1 flex-col">{children}</div>
      </div>
      <div
        role="separator"
        aria-orientation="vertical"
        data-testid={`${panelType}-sidebar-resize`}
        className="w-[3px] shrink-0 cursor-col-resize transition-colors hover:bg-ring/40 active:bg-ring/60"
        onMouseDown={handleMouseDown}
      />
      {/* 拖动期间盖住整个页面:鼠标划过终端 / 编辑器等内容时拖动不被它们截走,也不会选中文字。 */}
      {isResizing && (
        <div className="fixed inset-0 z-50 cursor-col-resize" data-testid={`${panelType}-sidebar-resize-overlay`} />
      )}
    </>
  );
}

/** Header refresh action: the icon spins and the button is disabled while `loading`. */
export function SidebarRefreshButton({
  onClick,
  loading,
  className,
}: {
  onClick: () => void;
  loading?: boolean;
  className?: string;
}) {
  const { t } = useTranslation();
  return (
    <Button
      variant="ghost"
      size="icon"
      className={cn("h-6 w-6", className)}
      onClick={onClick}
      disabled={loading}
      title={t("query.refreshTree")}
      aria-label={t("query.refreshTree")}
    >
      <RefreshCw className={cn("h-3.5 w-3.5", loading && "animate-spin")} />
    </Button>
  );
}
