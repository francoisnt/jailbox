// jailbox e2e proof extension, run by editor-smoke.sh inside the remote
// extension host. Its job is to prove the user-level guarantee: an editor
// opened through jailbox can execute a shell task in the mounted repo. On
// activation it writes an activation marker into the workspace, obtains the
// validation task — from .vscode/tasks.json when the editor discovers it in
// time, otherwise defined equivalently via the vscode.tasks API (recorded as
// task_source; diagnostic-only, not a pass/fail signal) — runs it, and
// records the task's real exit code. Unlike `codium --command ...` (which is
// fire-and-forget), every step here has an acknowledgment: activation is a
// guaranteed extension-host lifecycle event, and onDidEndTaskProcess reports
// whether the task process ran and how it exited.
//
// Result files are written atomically (tmp + rename) so the host-side test
// never reads a partial file through the bind mount.

const vscode = require('vscode');
const fs = require('fs');
const path = require('path');

// Must match the task label in the tasks.json fixture written by
// editor-smoke.sh:write_fixture and the marker names in editor-smoke.sh.
const TASK_LABEL = 'jailbox: validate remote session';
const ACTIVATION_MARKER = '.jailbox-editor-ext-activated';
const TASK_RESULT = '.jailbox-editor-task-result';
const GIT_MODE = '.jailbox-editor-git-mode';
const GIT_RESULT = '.jailbox-editor-git-result';
const TASK_DISCOVERY_MS = 45000;
// fetchTasks() can hang while task providers initialize; bound each call so
// the discovery loop actually retries instead of one call eating the budget.
const FETCH_ATTEMPT_TIMEOUT_MS = 5000;

function sleep(ms) {
    return new Promise((resolve) => setTimeout(resolve, ms));
}

function writeFileAtomic(dir, name, lines) {
    const tmp = path.join(dir, name + '.tmp');
    fs.writeFileSync(tmp, lines.join('\n') + '\n');
    fs.renameSync(tmp, path.join(dir, name));
}

async function findTask(deadline) {
    const stats = { task: undefined, attempts: 0, timeouts: 0, lastNames: [] };
    while (Date.now() < deadline) {
        stats.attempts += 1;
        const tasks = await Promise.race([
            vscode.tasks.fetchTasks(),
            sleep(FETCH_ATTEMPT_TIMEOUT_MS).then(() => undefined),
        ]);
        if (tasks === undefined) {
            stats.timeouts += 1;
        } else {
            stats.lastNames = tasks.map((t) => t.name);
            stats.task = tasks.find((t) => t.name === TASK_LABEL);
            if (stats.task) {
                return stats;
            }
        }
        await sleep(1000);
    }
    return stats;
}

// Fallback when tasks.json discovery times out: an identical task built
// through the API. Executing it still proves the editor's task and terminal
// machinery works in the remote workspace; only tasks.json discovery is
// bypassed, and task_source records that.
function synthesizeTask(folder) {
    return new vscode.Task(
        { type: 'shell', task: 'jailbox-editor-proof-fallback' },
        folder,
        TASK_LABEL,
        'jailbox',
        new vscode.ShellExecution('bash .vscode/jailbox-validate.sh', { cwd: folder.uri.fsPath })
    );
}

function runTask(task) {
    return new Promise((resolve, reject) => {
        const sub = vscode.tasks.onDidEndTaskProcess((e) => {
            if (e.execution.task.name === TASK_LABEL) {
                sub.dispose();
                resolve(e.exitCode);
            }
        });
        vscode.tasks.executeTask(task).then(undefined, (err) => {
            sub.dispose();
            reject(err);
        });
    });
}

async function validateEditorPermissions(root) {
    const open = async (name) => {
        const document = await vscode.workspace.openTextDocument(vscode.Uri.file(path.join(root, name)));
        return vscode.window.showTextDocument(document);
    };
    const readonly = await open('editor-protected.txt');
    const before = readonly.document.getText();
    await readonly.edit(edit => edit.insert(new vscode.Position(0, 0), 'unexpected edit'));
    if (readonly.document.getText() !== before || readonly.document.isDirty) {
        throw new Error('protected file accepted an editor edit');
    }
    const writable = await open('editor-work.txt');
    await writable.edit(edit => edit.insert(new vscode.Position(0, 0), 'editable '));
    if (!writable.document.isDirty || !writable.document.getText().startsWith('editable ')) {
        throw new Error('ordinary file did not accept an editor edit');
    }
    await vscode.commands.executeCommand('workbench.action.files.revert');
}

// Exercise the editor's actual built-in Git extension, rather than a shell
// task that happens to invoke Git. Only the dedicated relay fixture opts in.
async function validateGit(root, runId) {
    if (!fs.existsSync(path.join(root, GIT_MODE)) || fs.existsSync(path.join(root, GIT_RESULT))) {
        return;
    }
    const mode = fs.readFileSync(path.join(root, GIT_MODE), 'utf8').trim();
    const result = [`run_id=${runId}`, `mode=${mode}`];
    const expectRefusal = async (operation, reason) => {
        try {
            await operation();
        } catch (err) {
            if (String(err.stderr || err.message || err).includes(reason)) {
                return;
            }
            throw err;
        }
        throw new Error('Git push unexpectedly succeeded');
    };
    try {
        const extension = vscode.extensions.getExtension('vscode.git');
        if (!extension) throw new Error('built-in Git extension is unavailable');
        const api = (await extension.activate()).getAPI(1);
        const deadline = Date.now() + 30000;
        let repo;
        while (Date.now() < deadline) {
            repo = api.getRepository(vscode.Uri.file(root));
            if (repo) break;
            await sleep(500);
        }
        if (!repo) throw new Error('Git extension did not discover the workspace');
        await repo.status();
        const remotes = repo.state.remotes.map(remote => remote.name).sort();
        if (remotes.join(',') !== 'fork,jailbox-check,origin') throw new Error('unexpected Git remotes: ' + remotes);
        const checkBranch = async name => {
            await repo.push('jailbox-check', name);
            await repo.status();
            if (repo.state.HEAD && repo.state.HEAD.upstream) {
                throw new Error('a plain check push set the editor branch upstream');
            }
            if (repo.state.refs.some(ref => ref.remote === 'jailbox-check')) {
                throw new Error('a check push created an editor tracking ref');
            }
        };
        if (mode === 'direct') {
            await repo.createBranch('editor-work', true);
            const file = path.join(root, 'editor-work.txt');
            fs.writeFileSync(file, 'editor Git fixture\n');
            await repo.add([file]);
            await repo.commit('Editor Git fixture');
            await validateEditorPermissions(root);
            await checkBranch('editor-work');
            await repo.push('origin', 'editor-work', true);
            await repo.fetch('fork');
            await repo.status();
            const upstream = repo.state.HEAD && repo.state.HEAD.upstream;
            if (!upstream || upstream.remote !== 'origin' || upstream.name !== 'editor-work') {
                throw new Error('published branch did not track origin');
            }
            await expectRefusal(() => repo.push('fork', 'editor-work'), 'rejected by host remote fork');
        } else if (mode === 'hold') {
            await repo.createBranch('editor-held', true);
            await checkBranch('editor-held');
            await expectRefusal(() => repo.push('origin', 'editor-held', true), 'GIT_RELAY=hold refuses pushes');
        } else {
            throw new Error('invalid Git fixture mode');
        }
        result.push('status=ok');
    } catch (err) {
        result.push('status=failed', `error=${err && err.message ? err.message : String(err)}`);
    }
    writeFileAtomic(root, GIT_RESULT, result);
}

async function activate() {
    const folder = (vscode.workspace.workspaceFolders || [])[0];
    if (!folder || folder.uri.scheme !== 'file') {
        return;
    }
    const root = folder.uri.fsPath;

    let runId = '';
    try {
        runId = fs.readFileSync(path.join(root, '.jailbox-editor-run-id'), 'utf8').trim();
    } catch {
        // leave runId empty; the host-side run_id assertion will fail loudly
    }

    writeFileAtomic(root, ACTIVATION_MARKER, [
        `run_id=${runId}`,
        `remote_name=${vscode.env.remoteName || ''}`,
        `app_name=${vscode.env.appName}`,
        `activated_utc=${new Date().toISOString()}`,
    ]);

    await validateGit(root, runId);

    // A later activation can revisit this workspace; don't re-run the task
    // once a full result from a previous activation exists.
    if (fs.existsSync(path.join(root, TASK_RESULT))) {
        return;
    }

    // Read effective settings through the real editor configuration API.
    const sshSettings = vscode.workspace.getConfiguration('remote.SSH');
    const settings = {
        'files.readonlyFromPermissions': vscode.workspace.getConfiguration('files').get('readonlyFromPermissions'),
        'remote.SSH.configFile': sshSettings.get('configFile'),
        'remote.SSH.enableAgentForwarding': sshSettings.get('enableAgentForwarding'),
        'remote.autoForwardPorts': vscode.workspace.getConfiguration('remote').get('autoForwardPorts')
    };
    const proxy = vscode.workspace.getConfiguration('http').get('proxy');
    if (proxy) settings['http.proxy'] = proxy;
    writeFileAtomic(root, '.jailbox-editor-settings.json', [JSON.stringify(settings)]);

    const result = [`run_id=${runId}`];
    result.push(`workspace_trusted=${vscode.workspace.isTrusted ? 'yes' : 'no'}`);
    try {
        if (runId.endsWith('-egress')) {
            if (proxy) throw new Error('unexpected editor proxy setting');
            await new Promise((resolve, reject) => {
                const request = require('https').get('https://api.ipify.org/', response => {
                    response.resume();
                    response.on('error', reject);
                    response.on('end', () => response.statusCode === 200
                        ? resolve() : reject(new Error('HTTPS status ' + response.statusCode)));
                });
                const timer = setTimeout(() => request.destroy(new Error('HTTPS deadline exceeded')), 15000);
                request.on('error', reject);
                request.on('close', () => clearTimeout(timer));
            });
            result.push('allowed_https=yes');
        }
        const stats = await findTask(Date.now() + TASK_DISCOVERY_MS);
        result.push(`fetch_attempts=${stats.attempts}`);
        result.push(`fetch_timeouts=${stats.timeouts}`);
        let task = stats.task;
        if (task) {
            result.push('task_found=yes');
            result.push('task_source=workspace');
        } else {
            result.push('task_found=no');
            result.push(`fetched_task_names=${stats.lastNames.join(',')}`);
            result.push('task_source=synthesized');
            task = synthesizeTask(folder);
        }
        const exitCode = await runTask(task);
        result.push(`task_exit_code=${exitCode}`);
    } catch (err) {
        result.push(`task_error=${err && err.message ? err.message : String(err)}`);
    }
    writeFileAtomic(root, TASK_RESULT, result);
}

function deactivate() {}

module.exports = { activate, deactivate };
