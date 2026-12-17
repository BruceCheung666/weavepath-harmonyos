import { hvigor, HvigorPlugin } from '@ohos/hvigor';
import { hapTasks, OhosHapContext, OhosPluginId } from '@ohos/hvigor-ohos-plugin';
import * as fs from 'node:fs';
import * as path from 'node:path';

// Stage the selected Go bridge even when DevEco runs Hvigor directly. The
// shared libs directory may still contain a previous debug or USB lab build.
const nativeClient: HvigorPlugin = {
  pluginId: 'weavepath.native',
  apply(node) {
    const params = hvigor.getParameter();
    const product = params.getExtParam('product') || 'default';
    const release = product === 'apptest';
    const lab = params.getExtParam('deviceLab') === 'true';
    // Do not compete for the release client's navigation links when both
    // clients are installed. Change only the in-memory debug manifest.
    if (!release) {
      node.afterNodeEvaluate(() => {
        const context = node.getContext(OhosPluginId.OHOS_HAP_PLUGIN) as OhosHapContext;
        const manifest = context.getModuleJsonOpt();
        const main = manifest.module.abilities?.find(ability => ability.name === 'EntryAbility');
        const link = main?.skills?.find(skill => skill.actions?.includes('ohos.want.action.viewData'));
        if (link?.uris?.[0]?.scheme === 'weavepath') {
          link.uris[0].scheme = 'weavepathlab';
          context.setModuleJsonOpt(manifest);
        }
      });
    }
    node.registerTask({
      name: 'StageNativeClient',
      postDependencies: [product + '@ProcessLibs'],
      run() {
        const mode = params.getExtParam('buildMode') || 'debug';
        if ((release && (mode !== 'release' || lab)) || (!release && mode !== 'debug')) {
          throw new Error('Use apptest/release or default/debug. USB lab is debug only.');
        }
        const dir = node.getNodePath();
        const input = path.join(dir, '../probe/out', release ? 'release' : lab ? 'device-lab' : '');
        const output = path.join(dir, 'libs/arm64-v8a');
        fs.mkdirSync(output, {recursive: true});
        for (const library of ['libprobe.so', 'librouteprobe.so']) {
          const src = path.join(input, library);
          const dest = path.join(output, library);
          if (!fs.existsSync(src)) {
            throw new Error('Missing ' + library + '. Run ./build.sh' + (release ? ' --release' : '') + ' first.');
          }
          // Hvigor may have hard-linked the previous file into its cache.
          const tmp = dest + '.' + process.pid;
          fs.copyFileSync(src, tmp);
          fs.renameSync(tmp, dest);
        }
      }
    });
  }
};

export default { system: hapTasks, plugins: [nativeClient] };
