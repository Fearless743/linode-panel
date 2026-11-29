// Reicon 图标统一封装：18px 字形、1.5px 描边、透明 24×24 容器（见 DESIGN.md）。
import {
  Bell,
  Bolt,
  Check,
  CreditCard,
  Gear,
  Server,
  Users,
} from "reicon";

const ICONS = {
  instances: Server,
  accounts: CreditCard,
  tasks: Bolt,
  users: Users,
  agents: Gear,
  notify: Bell,
  check: Check,
};

export default function Icon({ name, className = "" }) {
  const Glyph = ICONS[name];
  if (!Glyph) return null;
  return (
    <span
      className={"icon" + (className ? " " + className : "")}
      aria-hidden="true"
      dangerouslySetInnerHTML={{
        __html: Glyph.toSvg({ size: 18, strokeWidth: 1.5 }),
      }}
    />
  );
}
