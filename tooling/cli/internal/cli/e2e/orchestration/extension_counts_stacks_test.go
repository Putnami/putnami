package orchestration

// javaFiles is a Maven module with one JUnit test. The workspace writes the
// one setting of the Java catalog, MAVEN_ARGS, in its native file.
var javaFiles = map[string]string{
	".gitignore":             ".putnami\ntarget\n",
	".java-version":          "21\n",
	".mvn/maven.config":      "--no-transfer-progress\n",
	"putnami.workspace.json": `{"name": "counts", "extensions": ["/.ext/java", "/.ext/dev"], "includes": ["lib"]}` + "\n",
	"lib/putnami.json":       `{"name": "lib", "extensions": ["@putnami/java"]}` + "\n",
	"lib/pom.xml": `<?xml version="1.0" encoding="UTF-8"?>
<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.example</groupId>
  <artifactId>lib</artifactId>
  <version>0.1.0</version>
  <packaging>jar</packaging>
  <properties>
    <maven.compiler.release>21</maven.compiler.release>
    <project.build.sourceEncoding>UTF-8</project.build.sourceEncoding>
  </properties>
  <dependencies>
    <dependency>
      <groupId>org.junit.jupiter</groupId>
      <artifactId>junit-jupiter</artifactId>
      <version>5.11.4</version>
      <scope>test</scope>
    </dependency>
  </dependencies>
  <build>
    <plugins>
      <plugin>
        <artifactId>maven-surefire-plugin</artifactId>
        <version>3.5.2</version>
      </plugin>
    </plugins>
  </build>
</project>
`,
	"lib/src/main/java/com/example/Add.java": "package com.example;\n\n/** Adds. */\npublic final class Add {\n" +
		"  private Add() {}\n\n  /** Returns a plus b. */\n  public static int add(int a, int b) {\n    return a + b;\n  }\n}\n",
	"lib/src/test/java/com/example/AddTest.java": "package com.example;\n\nimport static org.junit.jupiter.api.Assertions.assertEquals;\n\n" +
		"import org.junit.jupiter.api.Test;\n\nclass AddTest {\n  @Test\n  void adds() {\n    assertEquals(3, Add.add(1, 2));\n  }\n}\n",
}
