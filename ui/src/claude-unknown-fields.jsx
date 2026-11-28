import React from "react";
import { useTranslation } from "./interface-language.mjs";

// ClaudeUnknownFields tells that Claude's account file has members this
// version does not read; they are kept as they are (item 7).
export function ClaudeUnknownFields({ fields }) {
  const tr = useTranslation();
  if (!fields?.length) return null;
  return <p className="claude-profile-note" role="status">{tr("Claude 账号文件中有本版本无法识别的内容（{0}），已原样保留，未作修改。", fields.join(", "))}</p>;
}
