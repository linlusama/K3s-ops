<script setup lang="ts">
import {ref} from 'vue'
import OpsIcon from './OpsIcon.vue'
defineOptions({inheritAttrs:false})
const props=withDefaults(defineProps<{modelValue:string;label:string;placeholder?:string;maxlength?:number|string;disabled?:boolean;submit?:boolean;busy?:boolean;minlength?:number}>(),{maxlength:256,minlength:0})
const emit=defineEmits<{'update:modelValue':[value:string];search:[];clear:[]}>()
const input=ref<HTMLInputElement>()
function update(value:string){emit('update:modelValue',value)}
function clear(){update('');emit('clear');input.value?.focus()}
function search(){if(!props.disabled&&!props.busy&&props.modelValue.trim().length>=props.minlength)emit('search')}
function enter(e:KeyboardEvent){if(e.isComposing)return;if(props.submit){e.preventDefault();search()}}
</script>
<template>
 <div class="ops-search" :class="{'ops-search--disabled':disabled,'ops-search--submit':submit}" v-bind="$attrs">
  <OpsIcon name="search" :size="16"/>
  <input ref="input" type="search" :value="modelValue" :aria-label="label" :placeholder="placeholder" :maxlength="maxlength" :disabled="disabled" autocomplete="off" @input="update(($event.target as HTMLInputElement).value)" @keydown.enter="enter" @keydown.esc.stop.prevent="clear"/>
  <button v-if="modelValue&&!disabled" class="ops-search-clear" type="button" :aria-label="'清空'+label" title="清空搜索" @click="clear"><OpsIcon name="close" :size="14"/></button>
  <button v-if="submit" class="ops-search-submit" type="button" :disabled="disabled||busy||modelValue.trim().length<minlength" :aria-label="'执行'+label" @click="search"><OpsIcon v-if="busy" name="loader" :size="14" class="is-spinning"/>{{busy?'搜索中':'搜索'}}</button>
 </div>
</template>
<style scoped>
.ops-search{--search-height:40px;display:flex;align-items:center;gap:9px;box-sizing:border-box;min-width:0;width:280px;max-width:100%;height:var(--search-height);padding:0 11px;background:var(--panel);border:1px solid var(--border);border-radius:9px;color:var(--text-2);transition:border-color 160ms,box-shadow 160ms}
.ops-search:focus-within{border-color:var(--focus-border);box-shadow:0 0 0 3px var(--focus-halo)}.ops-search:hover:not(.ops-search--disabled){border-color:var(--control-hover)}
.ops-search>input{display:block;box-sizing:border-box;width:100%;min-width:0;flex:1;height:100%;margin:0;padding:0;border:0;border-radius:0;outline:0;background:transparent;box-shadow:none;color:var(--text-1);font:inherit;font-size:13px;line-height:normal;appearance:none}
.ops-search>input::placeholder{color:var(--placeholder);opacity:1}.ops-search>input::-webkit-search-cancel-button{display:none}
.ops-search>button{flex-shrink:0;display:inline-flex;align-items:center;justify-content:center;border:0;cursor:pointer;font-family:inherit}
.ops-search-clear{width:26px;height:26px;border-radius:6px;color:var(--text-2);background:transparent;padding:0}.ops-search-clear:hover{background:var(--surface-hover);color:var(--text-1)}
.ops-search--submit{padding-right:4px}.ops-search-submit{height:30px;padding:0 11px;gap:5px;border-radius:6px;background:var(--surface-inset);color:var(--text-1);font-size:12px;font-weight:550;white-space:nowrap}.ops-search-submit:hover:not(:disabled){background:var(--surface-selected)}.ops-search-submit:disabled{opacity:.45;cursor:default}
.ops-search button:focus-visible{outline:2px solid var(--focus);outline-offset:1px}.ops-search--disabled{background:var(--surface-subtle);opacity:.65}
@media(max-width:700px){.ops-search{width:100%}}
@media(prefers-reduced-motion:reduce){.ops-search{transition:none}}
</style>
