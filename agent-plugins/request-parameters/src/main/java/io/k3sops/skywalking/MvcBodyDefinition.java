package io.k3sops.skywalking;
import org.apache.skywalking.apm.agent.core.plugin.interceptor.*;
import org.apache.skywalking.apm.agent.core.plugin.interceptor.enhance.ClassInstanceMethodsEnhancePluginDefine;
import org.apache.skywalking.apm.agent.core.plugin.match.*;
import org.apache.skywalking.apm.dependencies.net.bytebuddy.description.method.MethodDescription;
import org.apache.skywalking.apm.dependencies.net.bytebuddy.matcher.*;
import static org.apache.skywalking.apm.dependencies.net.bytebuddy.matcher.ElementMatchers.*;
public class MvcBodyDefinition extends ClassInstanceMethodsEnhancePluginDefine {
 protected ClassMatch enhanceClass(){return NameMatch.byName("org.springframework.web.servlet.mvc.method.annotation.RequestResponseBodyMethodProcessor");}
 public ConstructorInterceptPoint[] getConstructorsInterceptPoints(){return new ConstructorInterceptPoint[0];}
 public InstanceMethodsInterceptPoint[] getInstanceMethodsInterceptPoints(){return new InstanceMethodsInterceptPoint[]{new InstanceMethodsInterceptPoint(){
  public ElementMatcher<MethodDescription> getMethodsMatcher(){return named("readWithMessageConverters").and(takesArguments(3));}
  public String getMethodsInterceptor(){return "io.k3sops.skywalking.MvcBodyInterceptor";}
  public boolean isOverrideArgs(){return false;}
 }};}
}
