package io.k3sops.skywalking;
import java.lang.reflect.Method;
import java.util.function.Consumer;
import java.util.function.Function;
import java.util.concurrent.atomic.AtomicBoolean;
import org.apache.skywalking.apm.agent.core.context.trace.AbstractSpan;
import org.apache.skywalking.apm.agent.core.plugin.interceptor.enhance.*;
/** Observe the same decoded emission. No subscribe, block, cache or body read. */
public class ReactiveBodyInterceptor implements InstanceMethodsAroundInterceptor {
 public void beforeMethod(EnhancedInstance o,Method m,Object[] args,Class<?>[] types,MethodInterceptResult result){}
 public Object afterMethod(EnhancedInstance o,Method m,Object[] args,Class<?>[] types,Object ret){
  final AbstractSpan span=BodyCapture.current();if(ret==null||span==null||!BodyCapture.enabled())return ret;
  final AtomicBoolean captured=new AtomicBoolean();
  try{return ret.getClass().getMethod("map",Function.class).invoke(ret,new Function<Object,Object>(){public Object apply(Object value){
   if(value!=null&&value.getClass().getName().startsWith("reactor.core.publisher.")){
    // Streaming Flux inputs are deliberately not sampled: a long-lived stream
    // must not append an unbounded series of tags or pretend to be a full body.
    if(!value.getClass().getName().startsWith("reactor.core.publisher.Mono"))return value;
    try{return value.getClass().getMethod("doOnNext",Consumer.class).invoke(value,new Consumer<Object>(){public void accept(Object decoded){if(captured.compareAndSet(false,true))BodyCapture.capture(span,decoded);}});}catch(Exception unavailable){return value;}
   }
   if(captured.compareAndSet(false,true))BodyCapture.capture(span,value);return value;
  }});}catch(Exception unavailable){return ret;}
 }
 public void handleMethodException(EnhancedInstance o,Method m,Object[] args,Class<?>[] types,Throwable t){}
}
