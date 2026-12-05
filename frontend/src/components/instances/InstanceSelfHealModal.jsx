// 实例级「被墙自愈」配置弹窗：检测参数按实例独立设置（自动换 IP）。
import { useEffect, useState } from "react";
import Modal from "../Modal";
import { getSelfHeal, setSelfHeal, deleteSelfHeal, checkSelfHeal } from "../../api";

function fmtTime(s) {
  if (!s) return "—";
  const d = new Date(s);
  if (isNaN(d.getTime())) return s;
  return d.toLocaleString();
}

export default function InstanceSelfHealModal({ instance, onClose, onSaved }) {
  const [enabled, setEnabled] = useState(false);
  const [port, setPort] = useState("22");
  const [threshold, setThreshold] = useState("3");
  const [intervalMin, setIntervalMin] = useState("5");
  const [maxPerDay, setMaxPerDay] = useState("3");
  const [rootPass, setRootPass] = useState("");
  const [cfg, setCfg] = useState(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState(null);

  function applyConfig(data) {
    if (!data) return;
    setCfg(data);
    setEnabled(!!data.enabled);
    setPort(String(data.port || 22));
    setThreshold(String(data.threshold || 3));
    setIntervalMin(String(Math.round((data.interval_seconds || 300) / 60) || 5));
    setMaxPerDay(String(data.max_rebuild_per_day || 3));
  }

  useEffect(() => {
    let alive = true;
    getSelfHeal(instance.id)
      .then((data) => {
        if (alive) applyConfig(data);
      })
      .catch(() => {})
      .finally(() => {
        if (alive) setLoading(false);
      });
    return () => {
      alive = false;
    };
  }, [instance.id]);

  async function save() {
    const p = parseInt(port, 10);
    const t = parseInt(threshold, 10);
    const m = parseInt(intervalMin, 10);
    const d = parseInt(maxPerDay, 10);
    if (!(p >= 1 && p <= 65535)) {
      setStatus({ msg: "检测端口必须在 1-65535 之间", cls: "error" });
      return;
    }
    if (!(t >= 1 && t <= 20)) {
      setStatus({ msg: "连续失败次数必须在 1-20 之间", cls: "error" });
      return;
    }
    if (!(m >= 1 && m <= 1440)) {
      setStatus({ msg: "检测间隔必须在 1-1440 分钟之间", cls: "error" });
      return;
    }
    if (!(d >= 0 && d <= 20)) {
      setStatus({ msg: "每日重建上限必须在 0-20 之间", cls: "error" });
      return;
    }
    setBusy(true);
    setStatus({ msg: "保存中…", cls: "" });
    try {
      const payload = {
        mode: enabled ? "rebuild" : "off",
        enabled,
        port: p,
        threshold: t,
        interval_seconds: m * 60,
        max_rebuild_per_day: d,
      };
      if (rootPass) payload.root_password = rootPass;
      const data = await setSelfHeal(instance.id, payload);
      applyConfig(data.self_heal || data);
      setRootPass("");
      setStatus({ msg: "已保存（仅该实例）", cls: "ok" });
      if (onSaved) onSaved();
    } catch (err) {
      setStatus({ msg: "保存失败：" + (err.message || "未知错误"), cls: "error" });
    } finally {
      setBusy(false);
    }
  }

  async function disable() {
    if (!window.confirm("关闭该实例的自愈监测？实例本身保留。")) return;
    setBusy(true);
    try {
      await deleteSelfHeal(instance.id);
      setStatus({ msg: "已关闭自愈", cls: "ok" });
      if (onSaved) onSaved();
    } catch (err) {
      setStatus({ msg: "关闭失败：" + (err.message || "未知错误"), cls: "error" });
    } finally {
      setBusy(false);
    }
  }

  async function checkNow() {
    setBusy(true);
    setStatus({ msg: "检测中…", cls: "" });
    try {
      applyConfig(await checkSelfHeal(instance.id));
      setStatus({ msg: "检测完成", cls: "ok" });
      if (onSaved) onSaved();
    } catch (err) {
      setStatus({ msg: "检测失败：" + (err.message || "未知错误"), cls: "error" });
    } finally {
      setBusy(false);
    }
  }

  const active = enabled;

  return (
    <Modal title={"自愈设置 · #" + instance.id + (instance.label ? " " + instance.label : "")} onClose={onClose}>
      {loading ? (
        <div className="users-empty">正在加载…</div>
      ) : (
        <>
          <div className="modal-field row">
            <label className="switch-line">
              <input
                type="checkbox"
                checked={enabled}
                onChange={(e) => setEnabled(e.target.checked)}
              />
              <span>启用自愈监测（被墙自动换 IP）</span>
            </label>
          </div>

          <div className="modal-grid">
            <div className="modal-field">
              <label>检测端口（TCP）</label>
              <input type="number" min="1" max="65535" value={port} onChange={(e) => setPort(e.target.value)} />
            </div>
            <div className="modal-field">
              <label>连续失败次数</label>
              <input type="number" min="1" max="20" value={threshold} onChange={(e) => setThreshold(e.target.value)} />
            </div>
            <div className="modal-field">
              <label>检测间隔（分钟）</label>
              <input type="number" min="1" max="1440" value={intervalMin} onChange={(e) => setIntervalMin(e.target.value)} />
            </div>
            <div className="modal-field">
              <label>每日重建上限</label>
              <input type="number" min="0" max="20" value={maxPerDay} onChange={(e) => setMaxPerDay(e.target.value)} />
            </div>
          </div>

          <div className="modal-field">
            <label>root 密码（重建时缺省回退，不回显明文）</label>
            <input
              type="password"
              value={rootPass}
              placeholder="留空表示不修改"
              onChange={(e) => setRootPass(e.target.value)}
            />
          </div>

          {cfg && active && (
            <div className="modal-detail auto-rebuild-state">
              <div>当前状态：{cfg.last_status || "—"}</div>
              <div>最近检测：{fmtTime(cfg.last_check_at)}</div>
              <div>详情：{cfg.last_detail || "—"}</div>
              <div>今日重建：{cfg.rebuilds_today || 0} / {cfg.max_rebuild_per_day || 3}</div>
            </div>
          )}

          <div className="actions" style={{ marginTop: 8 }}>
            <button className="btn btn-primary" type="button" disabled={busy} onClick={save}>
              {busy ? "处理中…" : "保存"}
            </button>
            {active && (
              <button className="btn btn-ghost" type="button" disabled={busy} onClick={checkNow}>
                立即检测
              </button>
            )}
            <button className="btn btn-danger" type="button" disabled={busy} onClick={disable}>
              关闭自愈
            </button>
          </div>

          {status && <div className={"boot-script-status " + status.cls} style={{ marginTop: 8 }}>{status.msg}</div>}
        </>
      )}
    </Modal>
  );
}
