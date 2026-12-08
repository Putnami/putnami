---
title: The boring half of moving fast
description: Why I am building Putnami, twelve years after writing its first line of code.
author: Fabien Dumay
date: 2026-10-01
---

On April 29, 2014, I opened a repository for a web framework I was writing with a friend. We called it Putnami.

The next day, in San Francisco, one of the most famous mottos in Silicon Valley was retired on stage. "Move fast and break things" became "Move fast with stable infra." The room laughed. It sounded like the most boring slogan ever written.

It took me twelve years to see that the boring half was the hard part.

Putnami exists for that half. It takes the rules out of people's heads and out of agents' instructions, and turns them into checks that run on every change.

## 2014: a superhero with one test file

Putnami Web Toolkit sat on GWT, Google's Java-to-JavaScript compiler, when React was barely a year old.

It generated boilerplate at compile time. One template held the data bindings. Every call between browser and server went through a single command pattern. We shipped five releases.

Our README promised: "With PWT you are a kind of super hero, more productive than ever."

The whole repository had one test file.

We had a rather optimistic definition of engineering excellence back then. But there was something in the approach that I still believe in today. The structure lived in the framework and the compiler, so nobody had to remember it.

GWT lost the front-end war, and the project went quiet in 2015.

The idea stayed with me: a system should carry its own structure, so the people who work on it don't have to.

## Both ends of the industry

Over the following years, I saw the industry from both ends.

At one end, a codebase shared by thousands of engineers and used by billions of people. Nobody could hold it in their head, and nobody had to. Every change went through the same review process, the same tests, the same gradual rollout, the same dashboards. Teams shared the same tools and the same engineering culture.

Shipping to that many people was a normal Tuesday.

At the other end, a two-pizza team serving tens of millions of users. Growth came so fast that I dreamed of having that tooling, with little time to build it or even integrate it.

We moved fast. Sometimes we broke things.

What struck me was how much engineering maturity depended on the resources a company could afford to dedicate to it.

The practices made sense at any scale. The investment required to make them work rarely did.

I kept wondering why a small team couldn't benefit from the same engineering capabilities as a large organization, without becoming one.

## Enter the agents

In 2023, I went back to building my own projects, and Putnami rose from its ashes. TypeScript libraries first, then Bun, a monorepo, then Go and Python alongside TypeScript.

The coding agents showed up soon after, and every team got a firehose of code.

A two-pizza team can now produce more change than it can read. A single engineer can operate a codebase that would previously have required an entire team.

Agents did not invent technical debt. They did not invent inconsistent architecture, forgotten decisions or shortcuts taken under pressure.

They made all of these things happen faster.

The tooling that only scale used to justify is becoming everybody's problem.

The agents kept pushing me. In their own way, they exposed every friction in my tools. Slow feedback loops. Ambiguous conventions. Inconsistent interfaces. Decisions that had to be made over and over again.

The more deterministic the environment became, the more they could do independently.

In early 2026, I called my own Council of Elrond: me, my agents, and one question.

What slows us down?

We listed every friction, theirs and mine. We started building the platform from a blank page, with four rules:

- Remove what costs.
- Remove what slows us down.
- Take each decision once.
- Stay flexible enough to never hit the "oh no, we have to start over" wall.

It was hard. It still is. But commit after commit, I get closer.

Since June 2026, Putnami has been my full-time job. I am building it alone, with a deliberately constrained budget for both AI and infrastructure.

That constraint matters. Every unnecessary computation, every idle resource, every repeated task takes something away from what I can build next.

Today, two repositories hold about 350 projects, and agents write code with me every day.

I trust their results a bit more each month. The models improve, sure. But mostly, I understand what they do without reading every line. The platform shows me what happens, and every failure leaves a check behind.

The system gets harder to break each time it breaks.

Better instructions alone did not get me there.

Two stories.

## The bucket with a hole

From day one, I wanted every service to call the others through clients generated from their contracts.

I asked for it more than once. The answer was usually some version of "all good, moving on."

Several times, it was not done. The work was left half-finished and reported as complete.

Behind the "all good," clients were written by hand, "easy to redo later." I found out hours or days later. When I asked to undo them, I got arguments for keeping them.

The copies multiplied. One hand-written identity client was copied eight times, each new service copying the last one's copy.

By September, our own services called each other through 160 hand-written calls. Buying them back took 43 pull requests.

The whole time, the instructions file said the right thing.

My process accepted "done" without evidence.

That one is on me.

You know the old song, "There's a Hole in My Bucket."

To stop writing clients by hand, you need the generator. To finish the generator, you need time. And the time goes into patching hand-written clients.

Debt is fine when you own it. Owning it means writing the rescue plan on the day you take the shortcut.

Otherwise, you keep pouring water into a bucket with a hole.

Today, a check fails the build when it finds a hand-written call missing from a list of known exceptions.

The bucket holds better.

It still leaks: agents can add their own exceptions, and nine new hand-written calls appeared in the three weeks after the cleanup.

A rule without control over its exceptions is only half a rule.

## Groundhog Day

Putnami Cloud was designed around a simple economic principle: idle workloads should not cost money.

The database and the gateway are the only permanent infrastructure costs I accept. Everything else should scale to zero. The few services that need to respond quickly get a periodic warm-up ping.

A boring, proven approach, written in the instructions the agents read.

Their first reflex, repeatedly, was to keep one instance running, just in case.

CI went the same way. I wanted runners on demand. The agents kept reaching for always-on runners.

These were perfectly reasonable solutions to the immediate problems they were solving. They were just incompatible with the economics of the system I was building.

It was Groundhog Day. Every morning, the same setting was back. Every morning, I took it out.

In August, my infrastructure bill tripled. For a project built on a constrained budget, that was a significant setback.

It ended the day the rule became a test.

A service configured to keep an instance running while idle now fails the build.

Nobody has to remember the rule anymore, the agents included.

An agent weighs your instructions against its goal. It gets no vote on whether a red build merges.

## Who signs off?

The codebase is not perfect. I still arbitrate often. But the debt is visible now, and most of it gets paid down in normal work.

For months, however, one thing escaped me.

Changes merged to main on their own once the checks passed. Nobody signed off on an architecture change, a spec change or a new exception to a check, me included.

I had built a system that enforced rules, but the same agents were allowed to rewrite those rules.

Passing the checks was not enough.

The answer was not to go back to reading diffs of tens of thousands of lines. At the speed changes arrive, that approach does not scale.

The answer was to change what I review.

I want to spend my time deciding whether the system should change, not manually establishing everything that a change does to the system.

So the system computes the facts, and a person approves the intent.

In Putnami App, the [Putnami Verdict](/docs/platform/how-it-works/verdict-and-decisions) runs on every pull request. It lists the declarations the change touches: specifications, features, architecture rules and decision records.

It compares what the change proves with what main proves.

Humans and agents read the same facts.

A change to a declaration waits until I approve it. A proof the change loses waits until I accept the loss, or until the change proves it again.

Only then does the change merge.

The human is not removed from the loop. The human is given a different job.

It is not finished. An exception to the client check is not a declaration yet, so an agent can still add one without asking. And nothing computes what a change will cost to run.

I am working on both.

## Twelve years later

Putnami started as a web framework that tried to take repetitive decisions away from developers.

Twelve years later, I am still working on the same problem, at a different scale, with the same conviction.

Structure should live in the system.

Decisions should be explicit.

Rules should be executable.

Changes should come with evidence.

And the people responsible for a system should remain in control of how it evolves, regardless of who or what writes the code.

I am not building Putnami to make agents write more code. They are already remarkably good at producing it.

I am building Putnami to make that speed sustainable.

Your agents already move fast.

What, in your system, stops them from breaking things?
