import { page, useLoaderData } from '@putnami/web';

export default page().render(function Posts() {
  const { posts } = useLoaderData<{ posts: string[] }>();
  return (
    <ul>
      {posts.map((post) => (
        <li key={post}>{post}</li>
      ))}
    </ul>
  );
});
