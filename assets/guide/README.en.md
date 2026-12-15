# pdf-watcher User Guide

Watch a local folder (e.g. Nutstore sync) for new **PDF / DOCX** files (and **ZIP** archives, which are unpacked automatically), resolve bibliographic metadata via Crossref / PubMed, then review the destination collection and confirm the import through the **Zotero 10 Local API**.

## Before you start

1. Install and open **Zotero 10+**
2. **Settings → Advanced**: enable “Allow other applications on this computer to communicate with Zotero”
3. Run `pdf-watcher.exe`. The startup notification shows watch status and opens Settings when clicked. Find the tray icon (system tray / overflow ^); **left or right-click** for the menu.
4. On first write, choose **Always Allow** in the Zotero dialog (not just Allow)

## Everyday use

1. Tray → **Add folder** (top-level only; subfolders are not watched)
2. Drop or sync PDF/DOCX or ZIP into that folder. After a ZIP stabilizes, the program unpacks it into the same folder and then identifies the extracted PDF/DOCX files; the original ZIP stays in place. A numeric suffix preserves existing files with the same name. Identification begins after the size and modification time remain unchanged for one minute; another change restarts the wait.
3. Select **View details** in the notification to check the destination collection and open the document or DOI. Choose **Confirm import** or **Attach to existing item**. Dismissed notifications remain available under **Pending review** in the tray after restart.
4. Collections: **pdf-watcher → folder name** (if two watches share a basename, names become `parent/folder`)

## Where metadata comes from

- Citation fields come from Crossref or PubMed. A single catalogue match requires supporting evidence in the document. When both catalogues return records, the app cross-checks them.
- The required model extracts title and identifier hints from the supplied document. Bibliographic fields come from matching catalogue records. Unresolved imports have a `[待核验]` (needs review) prefix.
- The app reads the embedded PDF title, identifiers and opening text. For complex layouts, Poppler's optional `pdftotext` on PATH can read the first page locally.

## Configure the model

Both providers use the Responses API for testing and recognition. Model discovery uses a separate `/models` endpoint. Restart the tray app after changing your Windows proxy settings.

Click **Open YAML** at the top right of Settings or choose **Help → Edit YAML** from the tray to open the active `settings.yaml` in Notepad.

Click the tray icon and open **Settings → AI models**. Choose **Add** to keep both OpenAI and DeepSeek or several models from the same provider. For each entry, enter its key, select **Fetch models**, choose a model and use **Test model**. Leaving the key blank keeps that entry’s saved key when its provider stays the same.

Select your preferred entry, choose **Set as default**, then **Save settings**. Each document starts with that entry. A timeout, failed request or empty result moves to the next configuration in list order. Each is tried once. Disabled entries and entries without keys are skipped.

Every document needs an enabled model with an API key. Recognition sends documents before you confirm the import. PDFs are sent in full by default. Enter 1–50 under System to send only the first pages. Failed trims are deferred. For supplement matching, the model also receives the batch and up to 40 recent verified import records from this library, including normalized titles, identifiers, filenames and matching keys. DOCX sends up to 3,000 opening characters. Use a file-capable model (deepseek-flash for DeepSeek). Temporary uploads expire after one hour and the app requests deletion after use. **System → Automatically import verified records** applies to newly verified documents.

Use **Library** for the Zotero local API address, default collection and PubMed settings. The new address takes effect automatically. Use **Folders** for paths, watch switches and ignored names. **System** includes language, autostart, file stability, queue capacity, index match window and log retention. Zero index days includes all indexed imports. The settings tabs use settings.yaml; the first launch creates it with default settings.

**Logs** shows today's latest 200 entries and refreshes every 5 seconds while open. Use **Open folder** for complete daily files. Logs are kept for 30 days by default; set **Log retention (days)** to 0 to keep them indefinitely. Cleanup only removes old `YYYY-MM-DD.log` files from the logs folder.

Open **Parameter guide** from any settings tab to see its group. Each entry includes the YAML key and explains its effect, such as how the poll interval relates to the stable window or how the index match window affects later attachments.

## Config and data locations

Everything under the user profile (not next to the exe):

| What | Path |
|------|------|
| Config | `%APPDATA%\pdf-watcher\settings.yaml` |
| Logs | `%APPDATA%\pdf-watcher\logs\` |
| Pending reviews and import index | `%APPDATA%\pdf-watcher\index.db` |

- Config is **hot-reloaded**
- Do **not** hand-edit `collectionId` / `collectionName`
- Do **not** delete `index.db` casually — Zotero items remain, but later attachments may not attach to prior items

## Attachments days later

Within the configured index match window, the app searches its own imports by DOI, PMID or a sufficiently long normalized title. When it finds a unique parent, the review shows the target paper. Select **Attach to existing item** to upload the attachment.

## FAQ

**Zotero not installed / not running**  
SQLite retains tasks waiting for Zotero, model configuration or a retry, along with **Pending review** records. They can resume after restart. Removing a folder or ignoring a file clears its queued tasks. Startup does not rescan folders.

**Still “connected” after closing the window?**  
Expected: if Zotero stays in the system tray, Local API (`127.0.0.1:23119`) is still up. Fully **Quit** Zotero from its tray icon; then pdf-watcher will show unavailable.

**No tray icon**  
Check the overflow area (^), or kill old processes and relaunch.

**403 / local API disabled**  
Enable local API in Zotero Advanced settings.

**need Always Allow**  
Grant Always Allow; `zotero.apiKey` will appear in config.

**Attachment missing in Zotero**  
Check that the original file is still at its recorded path. Open **Pending review** to retry an interrupted import using the existing item and attachment.

**Export Zotero collections**  
Exports the collection list (path/name/key) and opens it. Daily use still relies on auto `pdf-watcher/folder`; you usually do not need this.

## Build

```text
go build -ldflags="-H=windowsgui -s -w" -o pdf-watcher.exe .
```
