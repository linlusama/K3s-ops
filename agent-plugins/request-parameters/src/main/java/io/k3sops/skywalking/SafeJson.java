package io.k3sops.skywalking;

import java.lang.annotation.Annotation;
import java.lang.reflect.Array;
import java.lang.reflect.Field;
import java.lang.reflect.Modifier;
import java.nio.charset.StandardCharsets;
import java.util.IdentityHashMap;
import java.util.Map;
import java.util.regex.Pattern;
import org.apache.skywalking.apm.dependencies.com.google.gson.*;

/** Bounded inspection of already decoded arguments. Never invokes DTO getters,
 * consumes request streams, opens lazy collections or serializes framework objects. */
public final class SafeJson {
    private static final Pattern SENSITIVE=Pattern.compile("password|passwd|secret|token|authorization|apikey|accesskey|sessionid|cookie|credential|privatekey|^pwd$",Pattern.CASE_INSENSITIVE);
    private static final Pattern SECRET_TEXT=Pattern.compile("(?i)bearer\\s+\\S+|basic\\s+\\S+|eyJ[\\w-]+\\.[\\w-]+\\.[\\w-]+|(?:password|secret|token|api[_-]?key|authorization)[\\\"']?\\s*[:=]|https?://[^/@\\s]+:[^/@\\s]+@");
    private final IdentityHashMap<Object,Boolean> seen=new IdentityHashMap<Object,Boolean>();
    private int nodes=0;
    private boolean truncated=false;
    public static String encode(Object value){
        SafeJson encoder=new SafeJson();JsonElement tree=encoder.value(value,0);
        String raw=tree.toString();
        if(raw.getBytes(StandardCharsets.UTF_8).length>8000){
            JsonObject wrapper=new JsonObject();wrapper.addProperty("_captureTruncated",true);
            // The preview is already masked. Keep valid JSON rather than cutting
            // the wire JSON in the middle of a quoted credential or numeric ID.
            wrapper.addProperty("_preview",raw.substring(0,Math.min(1000,raw.length())));return wrapper.toString();
        }
        if(encoder.truncated&&tree.isJsonObject())tree.getAsJsonObject().addProperty("_captureTruncated",true);
        return tree.toString();
    }
    private JsonElement skipped(String reason){truncated=true;return new JsonPrimitive("["+reason+"]");}
    private static boolean sensitive(String name){return SENSITIVE.matcher(name.replaceAll("[-_. ]","")).find();}
    private JsonElement text(String s){
        if(SECRET_TEXT.matcher(s).find())return new JsonPrimitive("[已隐藏]");
        if(s.length()>512){s=s.substring(0,512)+"…";truncated=true;}return new JsonPrimitive(s);
    }
    private JsonElement value(Object v,int depth){
        if(v==null)return JsonNull.INSTANCE;
        if(++nodes>180||depth>5)return skipped("采集达到数量或层级限制");
        if(v instanceof String||v instanceof Character)return text(String.valueOf(v));
        if(v instanceof Boolean)return new JsonPrimitive((Boolean)v);
        if(v instanceof Number){String type=v.getClass().getName();if(type.startsWith("java.lang.")||type.equals("java.math.BigDecimal")||type.equals("java.math.BigInteger"))return new JsonPrimitive((Number)v);return skipped("自定义数值未采集");}
        if(v instanceof Enum)return new JsonPrimitive(((Enum<?>)v).name());
        Class<?> type=v.getClass();String name=type.getName();
        if(name.startsWith("java.time.")||name.equals("java.util.UUID"))return text(v.toString());
        if(seen.put(v,Boolean.TRUE)!=null)return skipped("重复引用");
        try{
            if(type.isArray()){
                if(type.getComponentType().isPrimitive()&&type.getComponentType()!=boolean.class)return skipped("二进制或原始数组未采集");
                JsonArray out=new JsonArray();int count=Array.getLength(v);for(int i=0;i<Math.min(count,25);i++)out.add(value(Array.get(v,i),depth+1));if(count>25)truncated=true;return out;
            }
            if(v instanceof Map&&name.startsWith("java.util.")){
                JsonObject out=new JsonObject();int count=0;
                for(Object item:((Map<?,?>)v).entrySet()){if(++count>30){truncated=true;break;}Map.Entry<?,?> e=(Map.Entry<?,?>)item;if(!(e.getKey() instanceof String))continue;String key=(String)e.getKey();if(key.length()>128){truncated=true;continue;}out.add(key,sensitive(key)?new JsonPrimitive("[已隐藏]"):value(e.getValue(),depth+1));}return out;
            }
            if(v instanceof Iterable&&name.startsWith("java.util.")){
                JsonArray out=new JsonArray();int count=0;for(Object e:(Iterable<?>)v){if(++count>25){truncated=true;break;}out.add(value(e,depth+1));}return out;
            }
            if(name.startsWith("java.")||name.startsWith("javax.")||name.startsWith("jakarta.")||name.startsWith("org.springframework.")||name.startsWith("reactor.")||name.startsWith("io.netty.")||name.startsWith("org.hibernate.")||name.contains("$$")||name.contains("$Proxy"))return skipped("框架或流式对象未采集");
            JsonObject out=new JsonObject();int count=0;
            for(Class<?> c=type;c!=null&&c!=Object.class;c=c.getSuperclass()){
                if(c.getName().startsWith("java."))break;
                for(Field f:c.getDeclaredFields()){
                    if(++count>50){truncated=true;return out;}
                    if(Modifier.isStatic(f.getModifiers())||Modifier.isTransient(f.getModifiers())||f.isSynthetic())continue;
                    String key=f.getName();boolean ignore=false;
                    for(Annotation a:f.getAnnotations()){
                        String annotation=a.annotationType().getName();
                        if(annotation.equals("com.fasterxml.jackson.annotation.JsonIgnore")){try{ignore=Boolean.TRUE.equals(a.annotationType().getMethod("value").invoke(a));}catch(Exception e){ignore=true;}}
                        if(annotation.equals("com.fasterxml.jackson.annotation.JsonProperty")){try{String renamed=(String)a.annotationType().getMethod("value").invoke(a);if(!renamed.isEmpty())key=renamed;}catch(Exception ignored){}}
                    }
                    if(ignore||out.has(key))continue;
                    if(sensitive(key)||sensitive(f.getName())){out.addProperty(key,"[已隐藏]");continue;}
                    try{if(!f.isAccessible())f.setAccessible(true);out.add(key,value(f.get(v),depth+1));}catch(Exception inaccessible){out.addProperty(key,"[无法读取]");}
                }
            }
            return out;
        }finally{seen.remove(v);}
    }
}
