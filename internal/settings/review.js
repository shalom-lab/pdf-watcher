"use strict";
const args = new URLSearchParams(location.hash.slice(1));
const token = args.get("token");
const list = document.getElementById("reviews");
const notice = document.getElementById("notice");
let english = !navigator.language.startsWith("zh");
const t = (zh, en) => english ? en : zh;
function node(tag, text) {
  const element = document.createElement(tag);
  element.textContent = text;
  return element;
}
async function api(action, row) {
  const response = await fetch("/review-api/" + action, {
    method: row ? "POST" : "GET", headers: {Authorization: "Bearer " + token, "Content-Type":"application/json"},
    body: row ? JSON.stringify({ID:row.ID,Revision:row.Revision}) : undefined
  });
  if (!response.ok) throw Error(await response.text());
  return response;
}
let busy = false;
async function act(action,row) {
  if (busy) return;
  busy = true;
  const block = document.getElementById(row.ID);
  const feedback = block?.querySelector(".action-status");
  const buttons = [...(block?.querySelectorAll("button") || [])];
  const disabled = buttons.map(button => button.disabled);
  const refresh = document.getElementById("refresh");
  refresh.disabled = true;
  buttons.forEach(button => { button.disabled = true; });
  try {
    const working = action === "approve" ? t("正在入库…","Importing…") : action === "open" ? t("正在打开原件…","Opening document…") : t("正在移除…","Removing…");
    if (feedback) { feedback.dataset.state = "working"; feedback.textContent = working; }
    notice.textContent = working;
    await api(action,row);
    const done = action === "approve" ? t("已入库","Imported") : action === "open" ? t("已打开原件","Opened document") : t("已移除","Removed");
    notice.textContent = done;
    if (feedback) { feedback.dataset.state = "saved"; feedback.textContent = done; }
    if (action !== "open") await load();
  } catch (error) {
    notice.textContent = error.message;
    if (feedback) { feedback.dataset.state = "error"; feedback.textContent = error.message; }
  } finally {
    buttons.forEach((button, i) => { button.disabled = disabled[i]; });
    refresh.disabled = false;
    busy = false;
  }
}
function card(row) {
  const block = document.createElement("section");
  block.id = row.ID;
  const record = row.TargetKey && row.LookupFamily ? row.Target : row.Record;
  const author = record.creators?.[0];
  block.append(node("h2",record.title),node("p",row.Path));
  const who = [author?.firstName,author?.lastName].filter(Boolean).join(" ");
  const source = (record.source || "unverified").replace("+ai-id","").replace("crossref","Crossref").replace("pubmed","PubMed").replace("+"," + ").replace("unverified",t("待核验","Unverified"));
  block.append(node("p",[who || t("作者未知","Unknown author"),record.date || t("年份未知","Unknown year"),source].join(" · ")));
  if (row.TargetKey) block.append(node("p",t("目标文献 · ","Attach to · ")+row.Target.title));
  if (row.Supplement && !row.TargetKey) block.append(node("p",t("等待正文入库后核对目标文献。","Waiting for a matching main paper.")));
  if (row.Record.warn) block.append(node("p",row.Record.warn));
  if (record.DOI) {
    const link = node("a","DOI · "+record.DOI);
    link.href = "https://doi.org/"+record.DOI.split("/").map(encodeURIComponent).join("/");
    link.target="_blank"; link.rel="noopener noreferrer";
    block.append(link);
  }
  const dest = row.Destination;
  if (dest) {
    const collection = dest.Path || (dest.Key ? t("文集键 ","Key ") + dest.Key
      : row.TargetKey ? t("沿用已有条目的文集","Keep existing collections") : t("未分类","Unfiled Items"));
    const line = node("p","");
    line.className = "review-collection";
    line.append(node("span",t("目标文集","Collection")),node("strong",collection));
    block.append(line);
  }
  const buttons = document.createElement("div");
  buttons.className="profile-actions";
  const feedback = node("p", "");
  feedback.className = "action-status";
  feedback.setAttribute("role", "status");
  for (const [action,label] of [
    ["approve",row.TargetKey || row.Supplement ? t("挂到已有条目","Attach to existing item") : t("确认入库","Confirm import")],
    ["open",t("打开原件","Open document")],["discard",t("移除待办","Dismiss")]
  ]) {
    const button = node("button",label);
    if (action !== "approve") button.className="secondary";
    button.disabled = (action === "discard" && row.Started) || (action === "approve" && row.Supplement && !row.TargetKey);
    button.onclick=()=>act(action,row);
    buttons.append(button);
  }
  block.append(buttons, feedback);
  return block;
}
async function load() {
  try {
    const data=await (await api("list")).json();
    english=data.language==="en";
    document.documentElement.lang=data.language;
    document.title="pdf-watcher · "+t("待确认","Pending review");
    document.getElementById("heading").textContent=t("待确认","Pending review");
    document.getElementById("refresh").textContent=t("刷新","Refresh");
    list.replaceChildren(...data.reviews.map(card));
    if (!data.reviews.length) list.append(node("p",t("没有待确认的文件。","No files pending review.")));
    return data.reviews;
  } catch(error) { notice.textContent=error.message; return []; }
}
document.getElementById("refresh").onclick=load;
load().then(rows=>{
  const id=args.get("id");
  if (!id) return;
  const row=rows.find(r=>r.ID===id);
  if (!row) { notice.textContent=t("这条待办已处理。","This review has already been handled.");return; }
  document.getElementById(id).scrollIntoView();
  if (args.get("action")==="approve") {
    args.delete("action");
    history.replaceState(null,"","#"+args.toString());
    if (args.get("v")===row.Revision) act("approve",row);
    else notice.textContent=t("条目已更新，请重新核对。","The entry changed. Please review it again.");
  }
});
