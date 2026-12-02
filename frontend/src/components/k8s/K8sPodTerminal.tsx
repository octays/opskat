import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Terminal as XTerminal } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import "@xterm/xterm/css/xterm.css";
import { EventsOff, EventsOn } from "@/lib/desktop";
import { ResizeK8sPodTerminal, StartK8sPodTerminal, StopK8sPodTerminal, WriteK8sPodTerminal } from "@clients/k8s";
import { bytesToBase64 } from "@/lib/terminalEncode";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@opskat/ui";
import { useTerminalThemeStore, toXtermTheme } from "@/stores/terminalThemeStore";
import { builtinThemes, defaultLightTheme, defaultDarkTheme } from "@/data/terminalThemes";
import { useResolvedTheme } from "@/components/theme-provider";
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
  for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
  return bytes;
}

/**
 * Pod 容器交互式终端（kubectl exec -it /bin/sh）。容器可在面板内切换——切换即
 * 重开会话；会话结束（退出/断连）在终端里提示，面板保持可切换容器重开。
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
  const [error, setError] = useState<string | null>(null);
  const wrapperRef = useRef<HTMLDivElement>(null);
  const termRef = useRef<XTerminal | null>(null);
  const fitRef = useRef<FitAddon | null>(null);
  const sessionRef = useRef("");

  const fontSize = useTerminalThemeStore((s) => s.fontSize);
  const scrollback = useTerminalThemeStore((s) => s.scrollback);
  const selectedThemeId = useTerminalThemeStore((s) => s.selectedThemeId);
  const customThemes = useTerminalThemeStore((s) => s.customThemes);
  const resolved = useResolvedTheme();

  const xtermTheme = useMemo(() => {
    if (selectedThemeId === "default") {
      return resolved === "light" ? toXtermTheme(defaultLightTheme) : toXtermTheme(defaultDarkTheme);
    }
    const theme =
      builtinThemes.find((th) => th.id === selectedThemeId) || customThemes.find((th) => th.id === selectedThemeId);
    return theme ? toXtermTheme(theme) : undefined;
  }, [selectedThemeId, customThemes, resolved]);

  // 终端实例与主题/字号联动（不重建会话）。ResizeObserver 让终端随面板尺寸
  // 自适应（窗口变化、侧栏开合、tab 布局调整都会改变容器大小），尺寸稳定后
  // 通知后端 resize——与 SSH 终端同一套策略（50ms 防抖）。
  useEffect(() => {
    if (!wrapperRef.current) return;
    const term = new XTerminal({ fontSize, scrollback, theme: xtermTheme, cursorBlink: true });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(wrapperRef.current);
    termRef.current = term;
    fitRef.current = fit;
    try {
      fit.fit();
    } catch {
      /* 布局未就绪时 fit 可能抛错，首帧后 observer 会再补一次 */
    }
    let resizeTimer = 0;
    const observer = new ResizeObserver(() => {
      clearTimeout(resizeTimer);
      resizeTimer = window.setTimeout(() => {
        try {
          fit.fit();
        } catch {
          return;
        }
        const dims = fit.proposeDimensions();
        if (dims && dims.cols > 0 && dims.rows > 0 && sessionRef.current) {
          ResizeK8sPodTerminal(sessionRef.current, dims.cols, dims.rows).catch(() => undefined);
        }
      }, 50);
    });
    observer.observe(wrapperRef.current);
    return () => {
      clearTimeout(resizeTimer);
      observer.disconnect();
      term.dispose();
      termRef.current = null;
    };
  }, [fontSize, scrollback, xtermTheme]);

  // 会话生命周期：按（资产, ns, pod, 容器）建立；卸载/切换时停掉旧会话。
  useEffect(() => {
    const term = termRef.current;
    if (!term || !container) return;
    setError(null);
    term.reset();
    term.write(`\x1b[90m${t("asset.k8sConnectingContainer", { container })}...\x1b[0m\r\n`);

    let sessionID = "";
    sessionRef.current = "";
    let alive = true;
    const cols = term.cols;
    const rows = term.rows;
    const cleanups: Array<() => void> = [];

    StartK8sPodTerminal(assetId, namespace, podName, container, cols, rows)
      .then((id) => {
        if (!alive) {
          StopK8sPodTerminal(id);
          return;
        }
        sessionID = id;
        sessionRef.current = id;
        term.reset();
        EventsOn(`k8s:terminal:${id}`, (data: string) => {
          term.write(base64ToBytes(data));
        });
        EventsOn(`k8s:terminal-closed:${id}`, (reason: string) => {
          term.write(`\r\n\x1b[90m${reason ? reason : t("asset.k8sTerminalClosed")}\x1b[0m\r\n`);
        });
        cleanups.push(() => {
          EventsOff(`k8s:terminal:${id}`, `k8s:terminal-closed:${id}`);
        });
      })
      .catch((e: unknown) => {
        setError(errorMessage(e));
      });

    const dataSub = term.onData((data) => {
      if (sessionID) {
        // 与 SSH 终端同款编码路径：UTF-8 字节 → base64，中文/组合键才不会丢。
        void WriteK8sPodTerminal(sessionID, bytesToBase64(new TextEncoder().encode(data))).catch(() => undefined);
      }
    });
    const resizeSub = term.onResize(({ cols, rows }) => {
      if (sessionID) {
        void ResizeK8sPodTerminal(sessionID, cols, rows).catch(() => undefined);
      }
    });

    return () => {
      alive = false;
      dataSub.dispose();
      resizeSub.dispose();
      for (const fn of cleanups) fn();
      if (sessionID) StopK8sPodTerminal(sessionID);
    };
  }, [assetId, namespace, podName, container, t]);

  // 从隐藏切回激活：display:none 期间尺寸为 0，重新显示后补一次 fit。
  useEffect(() => {
    if (!active) return;
    try {
      fitRef.current?.fit();
    } catch {
      /* 布局未就绪，resize 监听会再补 */
    }
  }, [active]);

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
      <div ref={wrapperRef} className="min-h-0 flex-1 rounded-md border bg-background p-1" />
    </div>
  );
}
