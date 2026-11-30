import {inject,type InjectionKey,type Ref} from 'vue'
export const logWorkspaceFocusKey:InjectionKey<Ref<boolean>>=Symbol('log-workspace-focus')
export function useLogWorkspaceFocus(){return inject(logWorkspaceFocusKey,undefined)}
