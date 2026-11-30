import { onScopeDispose, ref, shallowRef, watch } from 'vue'

/** Invalidate a preview immediately when its input changes, including in-flight responses. */
export function useLatestResult<T>(input:()=>unknown){
  const data=shallowRef<T|null>(null)
  const loading=ref(false)
  let version=0
  function invalidate(){version++;data.value=null;loading.value=false}
  watch(input,invalidate,{flush:'sync'})
  onScopeDispose(invalidate)
  async function run(load:()=>Promise<T>){
    const request=++version
    data.value=null;loading.value=true
    try{const result=await load();if(request===version)data.value=result}
    catch(error){if(request===version)throw error}
    finally{if(request===version)loading.value=false}
  }
  return {data,loading,run,invalidate}
}
