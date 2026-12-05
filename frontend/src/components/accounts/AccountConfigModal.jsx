// 账号级默认配置弹窗：开机脚本、root 密码（重建/自愈缺省回退用）。
// 自愈检测设置已改为实例级（见 InstanceSelfHealModal）。
import { useEffect, useState } from "react";
import Modal from "../Modal";
import { getAccountConfig, setAccountConfig } from "../../api";

export default function AccountConfigModal({ token, onClose, onSaved }) {
  const [script, setScript] = useState("");
  const [rootPass, setRootPass] = useState("");
  const [hasScript, setHasScript] = useState(false);
  const [hasPass, setHasPass] = useState(false);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [status, setStatus] = useState(null);

  function applyConfig(data) {
    if (!data) return;
    setHasScript(!!data.has_script);
    setScript(data.script || "");
    setHasPass(!!data.has_root_password);
  }

  useEffect(() => {
    let alive = true;
    getAccountConfig(token.id)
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
    setBusy(true);
    setStatus({ msg: "保存中…", cls: "" });
    try {
      const payload = { script };
      if (rootPass) payload.root_password = rootPass;
      const data = await setAccountConfig(token.id, payload);
      applyConfig(data);
      setRootPass("");
      setStatus({
        msg: data.has_script || data.has_root_password
          ? "已保存（作为实例缺省回退值）"
          : "已保存",
        cls: "ok",
      });
      if (onSaved) onSaved();
    } catch (err) {
      setStatus({ msg: "保存失败：" + (err.message || "未知错误"), cls: "error" });
    } finally {
      setBusy(false);
    }
  }

  return (
    <Modal title={"账号默认配置 · " + (token.label || "#" + token.id)} onClose={onClose}>
      {loading ? (
        <div className="users-empty">正在加载…</div>
      ) : (
        <>
          <div className="modal-field">
            <label>开机脚本（实例未单独设置时使用）</label>
            <textarea
              rows={6}
              value={script}
              onChange={(e) => setScript(e.target.value)}
              placeholder={hasScript ? "已保存，留空表示不修改" : "留空表示不修改"}
            />
          </div>

          <div className="modal-field">
            <label>root 密码（重建/自愈缺省回退，不回显明文）</label>
            <input
              type="password"
              value={rootPass}
              placeholder={hasPass ? "已保存，留空表示不修改" : "请输入 root 密码"}
              onChange={(e) => setRootPass(e.target.value)}
            />
          </div>

          <div className="actions" style={{ marginTop: 8 }}>
            <button className="btn btn-primary" type="button" disabled={busy} onClick={save}>
              {busy ? "处理中…" : "保存"}
            </button>
          </div>

          {status && (
            <div className={"boot-script-status " + status.cls} style={{ marginTop: 8 }}>
              {status.msg}
            </div>
          )}
        </>
      )}
    </Modal>
  );
}
