import { useCallback, useEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent } from "react";
import { useTranslation } from "react-i18next";
import { Copy } from "lucide-react";
import {
  Button,
  ContextMenu,
  ContextMenuTrigger,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuShortcut,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@opskat/ui";
import { EventsOff, EventsOn, ClipboardSetText } from "@/lib/desktop";
import { ResizeK8sPodTerminal, StartK8sPodTerminal, StopK8sPodTerminal, WriteK8sPodTerminal } from "@clients/k8s";
import { bytesToBase64 } from "@/lib/terminalEncode";
import { useShortcutStore, formatBinding } from "@/stores/shortcutStore";
import { useTerminalThemeStore, toXtermTheme } from "@/stores/terminalThemeStore";
import { builtinThemes, defaultLightTheme, defaultDarkTheme } from "@/data/terminalThemes";
import { withTerminalFontFallback, withTerminalFontIsolation } from "@/data/terminalFonts";
import { useResolvedTheme } from "@/components/theme-provider";
import {
  getOrCreateTerminal,
  getTerminalInstance,
  pasteFromClipboard,
  disposeTerminal,
} from "@/components/terminal/terminalRegistry";
import { getTerminalContextMenuAction } from "@/components/terminal/terminalContextMenuPolicy";
import { notifyCopied } from "@/lib/notify";
import { errorMessage } from "@/lib/errorMessage";

export interface K8sPodTerminalProps {
  assetId: number;
  namespace: string;
  podName: string;
  containers: { name: string }[];
  /** 受控容器：入口（详情页按钮的容器下拉）与面板内 Select 共用，切换即重开会话。 */
  container: string;
  onContainerChange: (container: string) => void;
  /** 面板常挂隐藏（切 tab 不卸载）；从隐藏切回激活时补一次 fit。 */
  active: boolean;
}

function base64ToBytes(b64: string): Uint8Array {
  const binary = atob(b64);
  const bytes = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i++) {
    bytes[i] = binary.charCodeAt(i);
  }
  return bytes;
}

/**
 * Pod 容器交互式终端（kubectl exec -it）。xterm 实例走 terminalRegistry——与
 * SSH 终端同一套交互：设置里的字号/字体/回滚/主题热更新（不重建会话）、
 * 选区复制（select-copy / popover / 右键菜单三种行为）、OSC52 剪贴板透传、
 * URL 高亮。容器切换即重开会话；会话结束在终端里提示，面板保持可切换重开。
 */
export function K8sPodTerminal({
  assetId,
  namespace,
  podName,
  containers,
  container,
  onContainerChange,
  active,
}: K8sPodTerminalProps) {
  const { t } = useTranslation();
  const wrapperRef = useRef<HTMLDivElement>(null);
  // registry 句柄按 (ns/pod/容器) 取：容器切换 = 换一个全新终端实例。
  const sessionKey = `k8sterm:${namespace}/${podName}/${container}`;
  const sessionRef = useRef("");
  const [error, setError] = useState<string | null>(null);
  const [hasSelection, setHasSelection] = useState(false);
  const [floatingCopyPosition, setFloatingCopyPosition] = useState<{ left: number; top: number } | null>(null);
  const lastAutoCopiedSelectionRef = useRef("");

  const shortcuts = useShortcutStore((s) => s.shortcuts);
  const fontSize = useTerminalThemeStore((s) => s.fontSize);
  const fontFamily = useTerminalThemeStore((s) => s.fontFamily);
  const scrollback = useTerminalThemeStore((s) => s.scrollback);
  const highlightLinks = useTerminalThemeStore((s) => s.highlightLinks);
  const osc52Clipboard = useTerminalThemeStore((s) => s.osc52ClipboardEnabled);
  const copyBehavior = useTerminalThemeStore((s) => s.copyBehavior);
  const selectedThemeId = useTerminalThemeStore((s) => s.selectedThemeId);
  const customThemes = useTerminalThemeStore((s) => s.customThemes);
  const resolvedTheme = useResolvedTheme();

  const xtermTheme = useMemo(() => {
    if (selectedThemeId === "default") {
      return resolvedTheme === "light" ? toXtermTheme(defaultLightTheme) : toXtermTheme(defaultDarkTheme);
    }
    const theme =
      builtinThemes.find((th) => th.id === selectedThemeId) || customThemes.find((th) => th.id === selectedThemeId);
    return theme ? toXtermTheme(theme) : undefined;
  }, [selectedThemeId, customThemes, resolvedTheme]);

  const copyText = useCallback(
    (selection: string) => {
      ClipboardSetText(selection)
        .then(() => notifyCopied(t("ssh.contextMenu.copied")))
        .catch(console.error);
      lastAutoCopiedSelectionRef.current = selection;
      return true;
    },
    [t]
  );

  const copySelection = useCallback(() => {
    const selection = getTerminalInstance(sessionKey)?.term.getSelection();
    if (!selection) return false;
    return copyText(selection);
  }, [copyText, sessionKey]);

  const handlePaste = useCallback(() => {
    pasteFromClipboard(sessionKey).catch(console.error);
  }, [sessionKey]);

  const handleSelectAll = useCallback(() => {
    getTerminalInstance(sessionKey)?.term.selectAll();
  }, [sessionKey]);

  // 终端实例：只在换 sessionKey（容器切换）时重建；wrapper 只是挂载宿主，xterm
  // 内容存活于 registry——设置变化经下方 options effect 热更新，不重建。
  useEffect(() => {
    const wrapper = wrapperRef.current;
    if (!wrapper) return;
    const inst = getOrCreateTerminal(sessionKey, {
      fontSize,
      fontFamily,
      theme: xtermTheme,
      scrollback,
      highlightLinks,
      osc52Clipboard,
    });
    wrapper.appendChild(inst.container);

    inst.bridge.setOnCopy(() => copySelection());
    inst.bridge.setOnPaste(() => handlePaste());
    inst.bridge.setOnSelectAll(() => handleSelectAll());

    const selDispose = inst.term.onSelectionChange(() => {
      const next = inst.term.getSelection();
      setHasSelection(!!next);
      if (!next) {
        setFloatingCopyPosition(null);
        lastAutoCopiedSelectionRef.current = "";
      }
    });
    setHasSelection(!!inst.term.getSelection());

    let resizeTimer = 0;
    const observer = new ResizeObserver(() => {
      clearTimeout(resizeTimer);
      resizeTimer = window.setTimeout(() => {
        try {
          inst.fitAddon.fit();
        } catch {
          return;
        }
        const dims = inst.fitAddon.proposeDimensions();
        if (dims && dims.cols > 0 && dims.rows > 0 && sessionRef.current) {
          ResizeK8sPodTerminal(sessionRef.current, dims.cols, dims.rows).catch(() => undefined);
        }
      }, 50);
    });
    observer.observe(wrapper);

    return () => {
      clearTimeout(resizeTimer);
      selDispose.dispose();
      observer.disconnect();
      // 组件卸载即整个 tab 关闭（常挂策略下切 tab 不卸载）：销毁终端与会话。
      if (inst.container.parentElement === wrapper) {
        wrapper.removeChild(inst.container);
      }
      disposeTerminal(sessionKey);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- 实例按 sessionKey 生命周期管理；设置项经 options effect 热更新
  }, [sessionKey]);

  // 后端会话生命周期：按（资产, ns, pod, 容器）建立；切换时停旧会话。初始尺寸
  // 取 fit 的量测（布局未就绪时退回 80x24），随后 ResizeObserver 持续同步。
  useEffect(() => {
    let alive = true;
    let sessionID = "";
    sessionRef.current = "";
    const inst = getTerminalInstance(sessionKey);
    if (!inst) return;
    inst.term.reset();
    inst.term.write(`\x1b[90m${t("asset.k8sConnectingContainer", { container })}...\x1b[0m\r\n`);

    let cols = 80;
    let rows = 24;
    try {
      const dims = inst.fitAddon.proposeDimensions();
      if (dims && dims.cols > 0 && dims.rows > 0) {
        cols = dims.cols;
        rows = dims.rows;
      }
    } catch {
      /* 布局未就绪用默认尺寸 */
    }
    const cleanups: Array<() => void> = [];

    StartK8sPodTerminal(assetId, namespace, podName, container, cols, rows)
      .then((id) => {
        if (!alive) {
          StopK8sPodTerminal(id);
          return;
        }
        sessionID = id;
        sessionRef.current = id;
        setError(null);
        inst.term.reset();
        EventsOn(`k8s:terminal:${id}`, (data: string) => {
          inst.term.write(base64ToBytes(data));
        });
        EventsOn(`k8s:terminal-closed:${id}`, (reason: string) => {
          inst.term.write(`\r\n\x1b[90m${reason ? reason : t("asset.k8sTerminalClosed")}\x1b[0m\r\n`);
        });
        cleanups.push(() => {
          EventsOff(`k8s:terminal:${id}`, `k8s:terminal-closed:${id}`);
        });
      })
      .catch((e: unknown) => {
        setError(errorMessage(e));
      });

    const dataSub = inst.term.onData((data) => {
      if (sessionID) {
        // 与 SSH 终端同款编码路径：UTF-8 字节 → base64，中文/组合键才不会丢。
        void WriteK8sPodTerminal(sessionID, bytesToBase64(new TextEncoder().encode(data))).catch(() => undefined);
      }
    });

    return () => {
      alive = false;
      dataSub.dispose();
      for (const fn of cleanups) fn();
      if (sessionID) StopK8sPodTerminal(sessionID);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- 会话按 (资产,ns,pod,容器)；t 稳定
  }, [assetId, namespace, podName, container, sessionKey]);

  // 设置热更新：字号/字体/回滚/主题/链接高亮/OSC52 改的是现有实例的 options，
  // 不重建会话（重建会清屏——正是此前改主题显示异常的根因）。
  useEffect(() => {
    const inst = getTerminalInstance(sessionKey);
    if (!inst) return;
    inst.term.options.theme = xtermTheme;
    inst.term.options.fontSize = fontSize;
    inst.term.options.fontFamily = withTerminalFontIsolation(sessionKey, withTerminalFontFallback(fontFamily));
    inst.term.options.scrollback = scrollback;
    inst.urlHighlighter.setEnabled(highlightLinks);
    inst.clipboardOsc52.setEnabled(osc52Clipboard);
    try {
      inst.fitAddon.fit();
    } catch {
      /* 布局未就绪，resize 监听会再补 */
    }
  }, [sessionKey, xtermTheme, fontSize, fontFamily, scrollback, highlightLinks, osc52Clipboard]);

  // 快捷键（复制/粘贴等）与 SSH 终端同一套绑定。
  useEffect(() => {
    getTerminalInstance(sessionKey)?.bridge.setShortcuts(shortcuts);
  }, [sessionKey, shortcuts]);

  // 从隐藏切回激活：display:none 期间尺寸为 0，重新显示后补一次 fit 并聚焦。
  useEffect(() => {
    getTerminalInstance(sessionKey)?.urlHighlighter.setActive(active);
    if (active) {
      requestAnimationFrame(() => {
        const inst = getTerminalInstance(sessionKey);
        if (!inst) return;
        try {
          inst.fitAddon.fit();
        } catch {
          return;
        }
        inst.term.focus();
      });
    }
  }, [active, sessionKey]);

  // 选区交互：与 SSH 终端同一套行为——select-copy 模式松开鼠标自动复制；
  // popover 模式在选区上方弹浮动按钮；右键按 copyBehavior 直接复制/粘贴或弹菜单。
  const handleTerminalMouseUp = useCallback(
    (event: ReactMouseEvent<HTMLDivElement>) => {
      if ((event.target as HTMLElement).closest("[data-terminal-selection-toolbar]")) return;
      requestAnimationFrame(() => {
        const wrapper = wrapperRef.current;
        const inst = getTerminalInstance(sessionKey);
        const selection = inst?.term.getSelection();
        setHasSelection(!!selection);
        if (!wrapper || !selection) {
          setFloatingCopyPosition(null);
          return;
        }
        if (copyBehavior === "select-copy-right-paste") {
          if (lastAutoCopiedSelectionRef.current !== selection) copySelection();
          setFloatingCopyPosition(null);
          return;
        }
        if (copyBehavior !== "popover-menu") {
          setFloatingCopyPosition(null);
          return;
        }
        const rect = wrapper.getBoundingClientRect();
        const left = Math.min(Math.max(event.clientX - rect.left, 36), Math.max(36, rect.width - 36));
        const top = Math.min(Math.max(event.clientY - rect.top - 40, 8), Math.max(8, rect.height - 40));
        setFloatingCopyPosition({ left, top });
      });
    },
    [copyBehavior, copySelection, sessionKey]
  );

  const handleTerminalContextMenuCapture = useCallback(
    (event: ReactMouseEvent<HTMLDivElement>) => {
      const selection = getTerminalInstance(sessionKey)?.term.getSelection();
      const action = getTerminalContextMenuAction(copyBehavior, selection);
      if (action === "menu") return;
      event.preventDefault();
      event.stopPropagation();
      if (action === "copy" && selection) {
        copyText(selection);
      } else {
        handlePaste();
      }
      requestAnimationFrame(() => getTerminalInstance(sessionKey)?.term.focus());
    },
    [copyBehavior, copyText, handlePaste, sessionKey]
  );

  return (
    <div className="flex h-full flex-col gap-2">
      <div className="flex items-center gap-2">
        <Select value={container} onValueChange={onContainerChange}>
          <SelectTrigger className="h-7 w-52 text-xs">
            <SelectValue placeholder={t("asset.k8sContainer")} />
          </SelectTrigger>
          <SelectContent>
            {containers.map((c) => (
              <SelectItem key={c.name} value={c.name} className="text-xs">
                {c.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {error && <span className="text-xs text-destructive">{error}</span>}
      </div>
      <ContextMenu
        onOpenChange={(open) => {
          if (!open) {
            requestAnimationFrame(() => getTerminalInstance(sessionKey)?.term.focus());
          }
        }}
      >
        <ContextMenuTrigger className="min-h-0 flex-1">
          <div
            ref={wrapperRef}
            data-testid="k8s-pod-terminal-wrapper"
            className="relative h-full w-full rounded-md border bg-background p-1"
            onMouseDown={() => setFloatingCopyPosition(null)}
            onMouseUp={handleTerminalMouseUp}
            onContextMenuCapture={handleTerminalContextMenuCapture}
          >
            {hasSelection && floatingCopyPosition && (
              <div
                data-terminal-selection-toolbar
                className="absolute z-20 h-8 shadow-md"
                style={{
                  left: floatingCopyPosition.left,
                  top: floatingCopyPosition.top,
                  transform: "translateX(-50%)",
                }}
                onMouseDown={(event) => {
                  event.preventDefault();
                  event.stopPropagation();
                }}
                onMouseUp={(event) => {
                  event.preventDefault();
                  event.stopPropagation();
                }}
                onClick={(event) => {
                  event.preventDefault();
                  event.stopPropagation();
                }}
              >
                <div className="flex h-8 items-center rounded-md border bg-popover p-0.5 text-popover-foreground shadow-md">
                  <Button
                    type="button"
                    size="icon"
                    variant="ghost"
                    className="h-7 w-7"
                    title={t("ssh.contextMenu.copy")}
                    aria-label={t("ssh.contextMenu.copy")}
                    onClick={() => copySelection()}
                  >
                    <Copy className="h-3.5 w-3.5" />
                  </Button>
                </div>
              </div>
            )}
          </div>
        </ContextMenuTrigger>
        <ContextMenuContent>
          <ContextMenuItem onClick={() => copySelection()} disabled={!hasSelection}>
            {t("ssh.contextMenu.copy")}
            <ContextMenuShortcut>{formatBinding(shortcuts["terminal.copy"])}</ContextMenuShortcut>
          </ContextMenuItem>
          <ContextMenuItem onClick={handlePaste}>
            {t("ssh.contextMenu.paste")}
            <ContextMenuShortcut>{formatBinding(shortcuts["terminal.paste"])}</ContextMenuShortcut>
          </ContextMenuItem>
          <ContextMenuSeparator />
          <ContextMenuItem onClick={handleSelectAll}>
            {t("ssh.contextMenu.selectAll")}
            <ContextMenuShortcut>{formatBinding(shortcuts["terminal.selectAll"])}</ContextMenuShortcut>
          </ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>
    </div>
  );
}
