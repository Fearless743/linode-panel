// 账号级「被墙自愈」统一配置弹窗：脚本、root 密码、检测参数
// 同账号所有实例共用。
import { useEffect, useState } from "react";
import Modal from "../Modal";
import { getSelfHeal, setSelfHeal, deleteSelfHeal, checkSelfHeal } from "../../api";

function fmtTime(s) {
  if (!s) return "—";
  const d = new Date(s);
  if (isNaN(d.getTime())) return s;
  return d.toLocaleString();
}

export default function AccountConfigModal({ token, onClose, onSaved, instances }) {
  const [enabled, setEnabled] = useState(false);
  const [script, setScript] = useState("");
  const [clearScript, setClearScript] = useState(false);
  const [rootPass, setRootPass] = useState("");
  const [port, setPort] = useState("22");
  const [threshold, setThreshold] = useState("3");
  const [intervalMin, setIntervalMin] = useState("5");
  const [hasPass, setHasPass] = useState(false);
  const [cfg, setCfg] = useState(null);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState(null);
  const list = Array.isArray(instances) ? instances : [];

  function applyConfig(data) {
    if (!data) return;
    setCfg(data);
    setEnabled(!!data.enabled);
    setScript(data.script || "");
    setPort(String(data.port || 22));
    setThreshold(String(data.threshold || 3));
    setIntervalMin(String(Math.round((data.interval_seconds || 300) / 60) || 5));
    setHasPass(!!data.has_root_password);
  }

  useEffect(() => {
    let alive = true;
    getSelfHeal(token.id)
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
  }, [token.id]);

  async function save() {
    const p = parseInt(port, 10);
    const t = parseInt(threshold, 10);
    const m = parseInt(intervalMin, 10);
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
    setBusy(true);
    setStatus({ msg: "保存中…", cls: "" });
    try {
      const payload = {
        enabled,
        port: p,
        threshold: t,
        interval_seconds: m * 60,
        script: clearScript ? "" : script,
      };
      if (rootPass) payload.root_password = rootPass;
      const data = await setSelfHeal(token.id, payload);
      applyConfig(data.self_heal || data);
      setHasPass(!!(data.self_heal || data).has_root_password);
      setStatus({
        msg: data.warning ? "已保存，但备用机创建失败：" + data.warning : "已保存（同账号所有实例共用）",
        cls: data.warning ? "error" : "ok",
      });
      if (onSaved) onSaved();
    } catch (err) {
      setStatus({ msg: "保存失败：" + (err.message || "未知错误"), cls: "error" });
    } finally {
      setBusy(false);
      setRootPass("");
    }
  }

  async function disable() {
    if (!window.confirm("关闭该账号的自愈监测？实例与配置会保留。")) return;
    setBusy(true);
    try {
      await deleteSelfHeal(token.id);
      applyConfig(await getSelfHeal(token.id));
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
      applyConfig(await checkSelfHeal(token.id));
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
    <Modal title={"自愈设置 · " + (token.label || "#" + token.id)} onClose={onClose}>
      {loading ? (
        <div className="users-empty">正在加载…</div>
      ) : (
        <>
          <div className="modal-field row">
            <label className="switch-line">
              <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
              <span>启用自愈监测</span>
            </label>
          </div>

          <div className="modal-field">
            <label>开机脚本</label>
            <textarea rows={6} value={script} onChange={(e) => { setScript(e.target.value); setClearScript(false); }} />
            <label className="switch-line">
              <input type="checkbox" checked={clearScript} onChange={(e) => setClearScript(e.target.checked)} />
              <span>清除已保存的脚本</span>
            </label>
          </div>

          <div className="modal-field">
            <label>root 密码（用于 Lish 控制台执行开机脚本 / 重建，不回显明文）</label>
            <input type="password" value={rootPass} placeholder={hasPass ? "已保存，留空表示不修改" : "请输入 root 密码"} onChange={(e) => setRootPass(e.target.value)} />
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
          </div>

          {cfg && active && (
            <div className="modal-detail auto-rebuild-state">
              <div>当前状态：{cfg.last_status || "—"}</div>
              <div>最近检测：{fmtTime(cfg.last_check_at)}</div>
              <div>详情：{cfg.last_detail || "—"}</div>
              {Array.isArray(cfg.instances) && (
                <div style={{ maxHeight: 160, overflow: "auto" }}>
                  {cfg.instances.map((it) => (
                    <div key={it.instance_id}>
                      #{it.instance_id} · {it.last_status || "idle"} · 失败 {it.fail_count}
                    </div>
                  ))}
                </div>
              )}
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
