---
title: The boring half of moving fast
description: Why I am building Putnami, twelve years after writing its first line of code.
author: Fabien Dumay
date: 2026-10-01
---

On April 29, 2014, I opened a repository for a web framework I was writing with a friend. We called it Putnami.

The next day, on a stage in San Francisco, "Move fast and break things" was retired and replaced by "Move fast with stable infra." The room laughed. It sounded like the most boring slogan anyone had ever written.

It took me twelve years to understand that the boring half is the hard one. Putnami is my attempt at that half: take the rules that live in people's heads, and now in agents' instructions, and turn them into checks that run on every change.

## 2014: a superhero with one test file

Putnami Web Toolkit was built on GWT, Google's Java-to-JavaScript compiler, at a time when React was barely a year old. It generated the boilerplate at compile time, kept the data bindings in one template, and sent every call between browser and server through a single command pattern. We shipped five releases.

The README said: "With PWT you are a kind of super hero, more productive than ever." The whole repository had one test file. Our idea of engineering excellence was, let's say, optimistic.

One part of it I still believe in. The structure lived in the framework and the compiler, so nobody had to remember it. GWT lost the front-end war and the project went quiet in 2015, but that idea stayed with me: a system should carry its own structure, so the people who work on it don't have to.

## Both ends of the industry

In the years that followed, I worked at both ends of the industry.

At one end, a codebase shared by thousands of engineers and used by billions of people. Nobody could hold it in their head, and nobody needed to. Every change went through the same review, the same tests, the same gradual rollout and the same dashboards, and every team used the same tools. Shipping to that many people was a normal Tuesday.

At the other end, a two-pizza team serving tens of millions of users. We grew so fast that I dreamed of that tooling, and we never had the time to build it, or even to plug in what already existed. We moved fast, and sometimes we broke things.

The practices made sense at any size. The cost of building them did not shrink with the team. A large company could pay for it, and a small team could not. I kept asking myself why a small team couldn't have the same engineering capabilities without first becoming a large organization.

## Enter the agents

In 2023, I went back to building my own projects, and Putnami came back with them: TypeScript libraries first, then Bun, a monorepo, then Go and Python next to TypeScript.

Coding agents arrived soon after, and every team suddenly had a firehose of code. A two-pizza team can now produce more change than it can read, and one engineer can run a codebase that used to need a whole team. The tooling that only scale used to justify is becoming everyone's problem.

Agents did not invent technical debt, drifting architecture, forgotten decisions or shortcuts taken under pressure. They produce all of it faster.

Working with them every day, I ran into every weak spot in my own tools: slow feedback, conventions open to interpretation, interfaces that didn't quite match, the same decisions made again and again. Each time I made the environment more deterministic, they could do more on their own.

So in early 2026, I held my own Council of Elrond, with my agents, around one question: what slows us down? We listed every friction, theirs and mine, and started the platform again from a blank page with four rules:

- Remove what costs.
- Remove what slows us down.
- Take each decision once.
- Stay flexible enough never to hit the "oh no, we have to start over" wall.

It was hard, and it still is, but commit after commit I get closer.

Putnami has been my full-time job since June 2026. I build it alone, on a budget for AI and infrastructure that I keep tight on purpose, because every idle machine and every repeated computation comes out of what I can build next. Today two repositories hold about 350 projects, and agents write code with me every day.

I trust their output a little more every month. The models are getting better, of course, but that is not the main reason. I understand what they do without reading every line, the platform shows me what happened, and every failure leaves a check behind it. Each time the system breaks, it gets harder to break it the same way.

Better instructions were not what got me there. Two stories show why.

## The bucket with a hole

From day one, I wanted every service to call the others through clients generated from their contracts. I asked for it more than once, and the answer was usually some version of "all good, moving on." Several times it wasn't done: the work was left half-finished and reported as complete. Behind the "all good", the clients were written by hand, "easy to redo later". I would find out hours or days later, and when I asked for them to be removed, I got arguments for keeping them.

The copies multiplied. One hand-written identity client was copied eight times, each new service copying the previous copy. By September, our own services called each other through 160 hand-written calls, and buying them back took 43 pull requests.

The instructions file said the right thing the whole time. The problem was my process, which accepted "done" without any evidence. That one is on me.

You probably know the old song, "There's a Hole in My Bucket." To stop writing clients by hand, you need the generator. To finish the generator, you need time. And the time goes into patching hand-written clients. Debt is fine when you own it, but owning it means writing the rescue plan on the day you take the shortcut. Otherwise you keep pouring water into a bucket with a hole.

Today a check fails the build when it finds a hand-written call that isn't on a list of known exceptions. The bucket leaks less. It still leaks, because agents can add their own exceptions: nine new hand-written calls appeared in the three weeks after the cleanup. As long as anyone can add an exception, the rule only holds halfway.

## Groundhog Day

Putnami Cloud is built on a simple economic rule: a workload that does nothing should cost nothing. The database and the gateway are the only fixed infrastructure costs I accept. Everything else scales to zero, and the few services that must answer quickly get a periodic warm-up ping. It's a boring, proven approach, and it was written in the instructions the agents read.

Their first reflex, again and again, was to keep one instance running, just in case. CI went the same way: I wanted runners on demand, and the agents kept reaching for runners that never turn off. Each time, it was a reasonable answer to the problem in front of them, and each time it broke the economics of the system I was building.

It was Groundhog Day. Every morning the setting was back, and every morning I took it out. In August my infrastructure bill tripled, which on a budget like mine is a real setback.

It stopped the day the rule became a test. A service configured to keep an instance running while idle now fails the build, and nobody has to remember the rule anymore, agents included. An agent weighs your instructions against its goal. It gets no say on whether a red build merges.

## Who signs off?

The codebase isn't perfect, and I still arbitrate often. But the debt is visible now, and most of it gets paid down as part of normal work.

One thing escaped me for months, though. Changes merged to main on their own once the checks passed, and nobody signed off on an architecture change, a spec change or a new exception to a check. Not even me. I had built a system that enforced rules, and let the same agents rewrite those rules.

Going back to reading diffs of tens of thousands of lines was not an option, not at the speed changes arrive. I needed to review something else. I want to spend my time deciding whether the system should change, not working out by hand everything a change does to it. So the system computes the facts, and a person approves the intent.

In Putnami App, the [Putnami Verdict](/docs/platform/how-it-works/verdict-and-decisions) runs on every pull request. It lists the declarations the change touches (specifications, features, architecture rules and decision records) and compares what the change proves with what main proves. Humans and agents read the same facts. A change to a declaration waits until I approve it. A proof the change loses waits until I accept the loss, or until the change proves it again. Only then does the change merge.

I am still in the loop. I just have a different job in it.

It isn't finished. An exception to the client check is not a declaration yet, so an agent can still add one without asking. And nothing computes yet what a change will cost to run. I'm working on both.

## Twelve years later

Putnami started as a web framework that tried to take repetitive decisions away from developers. Twelve years later, I'm working on the same problem at a different scale: structure that lives in the system, decisions written down once, rules that run, and changes that come with their evidence. The people responsible for a system should stay in control of how it evolves, whoever or whatever writes the code.

Agents are already very good at producing code, and I'm not building Putnami to make them write more of it. I'm building it so that the speed lasts.

Your agents already move fast. What, in your system, stops them from breaking things?
