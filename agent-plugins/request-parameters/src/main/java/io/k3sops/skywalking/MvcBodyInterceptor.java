package io.k3sops.skywalking;
import java.lang.reflect.Method;
import org.apache.skywalking.apm.agent.core.plugin.interceptor.enhance.*;
public class MvcBodyInterceptor implements InstanceMethodsAroundInterceptor {
 public void beforeMethod(EnhancedInstance o,Method m,Object[] args,Class<?>[] types,MethodInterceptResult result){}
 public Object afterMethod(EnhancedInstance o,Method m,Object[] args,Class<?>[] types,Object ret){BodyCapture.capture(BodyCapture.current(),ret);return ret;}
 public void handleMethodException(EnhancedInstance o,Method m,Object[] args,Class<?>[] types,Throwable t){}
}
