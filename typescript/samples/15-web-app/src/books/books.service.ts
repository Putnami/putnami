// src/books/books.service.ts
import { NotFoundException } from '@putnami/application';
import type { Repository } from '@putnami/database';
import type { Book, BooksTable } from './books.table';

export class BookService {
  constructor(private readonly books: Repository<typeof BooksTable>) {}

  list() {
    return this.books.find({}, { orderBy: 'createdAt DESC, id', limit: 100 });
  }

  async get(id: string) {
    const book = await this.books.get({ id });
    if (!book) throw new NotFoundException(`No book ${id}`);
    return book;
  }

  add(title: string, author: string) {
    return this.books.save({ id: crypto.randomUUID(), title, author });
  }

  update(book: Book) {
    return this.books.save(book);
  }
}
